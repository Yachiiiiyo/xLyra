package gateway

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"xlyra/server/internal/textxform"
)

type streamCaptureState struct {
	responseModel            string
	usage                    completionUsage
	sawDone                  bool
	streamCompleted          bool
	endReason                string
	errorDetail              string
	semanticFailure          *upstreamSemanticFailure
	firstByteLatency         int64
	malformedLines           int
	annotations              []any
	preOutputEventsBuffered  int
	preOutputFailureDeferred bool
	preOutputCommitEventType string
	webSearchRequests        int
	sseRepairs               []string
}

func proxyUpstreamStream(
	ctx context.Context,
	w http.ResponseWriter,
	resp *http.Response,
	startedAt time.Time,
) (streamCaptureState, bool, error) {
	return proxyUpstreamStreamSanitized(ctx, w, resp, startedAt, canonicalProtocolOpenAIChat, inspectOpenAIChatStreamLine, sanitizeChatEventBlock)
}

func proxyUpstreamStreamWithInspector(
	ctx context.Context,
	w http.ResponseWriter,
	resp *http.Response,
	startedAt time.Time,
	inspectLine func([]byte, *streamCaptureState),
) (streamCaptureState, bool, error) {
	return proxyUpstreamStreamSanitized(ctx, w, resp, startedAt, "", inspectLine, nil)
}

func proxyUpstreamStreamSanitized(
	ctx context.Context,
	w http.ResponseWriter,
	resp *http.Response,
	startedAt time.Time,
	protocol canonicalProtocol,
	inspectLine func([]byte, *streamCaptureState),
	sanitize func([]byte) ([]byte, []string),
) (streamCaptureState, bool, error) {
	capture := streamCaptureState{}
	if resp == nil || resp.Body == nil {
		capture.endReason = "upstream_stream_missing_body"
		return capture, false, fmt.Errorf("upstream stream body is not available")
	}

	flusher, _ := w.(http.Flusher)
	reader := bufio.NewReader(resp.Body)
	headersWritten := false
	var client *protocolSSEExit
	// A stream without sanitizing, such as Gemini passthrough, still needs
	// the exit when the request's placeholders must be restored.
	if sanitize != nil || textxform.RestoringSessionFromContext(ctx) != nil {
		client = newProtocolSSEExit(ctx, w, flusher, &capture, sanitize)
	}

	writeHeaders := func() {
		if headersWritten {
			return
		}
		copyStreamingHeaders(w.Header(), resp.Header)
		w.WriteHeader(resp.StatusCode)
		headersWritten = true
	}
	writeChunk := func(p []byte) error {
		if client != nil {
			return client.Write(p)
		}
		if _, writeErr := w.Write(p); writeErr != nil {
			return writeErr
		}
		if flusher != nil {
			flusher.Flush()
		}
		return nil
	}

	if holdsPreOutput(protocol) {
		replay, err := holdUpstreamPreOutput(ctx, reader, protocol, &capture, startedAt, inspectLine)
		if replay == nil {
			return capture, false, err
		}
		reader = replay
	}

	for {
		if err := ctx.Err(); err != nil {
			if capture.endReason == "" {
				capture.endReason = "downstream_client_cancelled"
			}
			if headersWritten {
				return capture, true, err
			}
			return capture, false, err
		}

		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			observeUpstreamStreamModel(line, &capture)
			if !headersWritten {
				capture.firstByteLatency = firstNonZero(capture.firstByteLatency, time.Since(startedAt).Milliseconds())
				writeHeaders()
			}
			if writeErr := writeChunk(line); writeErr != nil {
				if capture.endReason == "" {
					capture.endReason = "downstream_stream_write_failed"
				}
				return capture, headersWritten, writeErr
			}
			if inspectLine != nil {
				inspectLine(line, &capture)
			}
		}

		if err == nil {
			continue
		}
		if client != nil {
			if finishErr := client.Finish(); finishErr != nil {
				if capture.endReason == "" {
					capture.endReason = "downstream_stream_write_failed"
				}
				return capture, headersWritten, finishErr
			}
		}
		if err == io.EOF {
			if capture.streamCompleted || capture.sawDone {
				capture.streamCompleted = true
				if capture.endReason == "" {
					capture.endReason = "done"
				}
			} else if capture.endReason != "" {
				// Preserve semantic terminal states detected from stream events.
			} else if headersWritten {
				capture.endReason = "upstream_stream_eof"
			} else {
				capture.endReason = "upstream_stream_empty"
			}
			return capture, headersWritten, nil
		}
		if capture.endReason == "" && (capture.streamCompleted || capture.sawDone) {
			capture.streamCompleted = true
			capture.endReason = "done"
			return capture, headersWritten, nil
		}
		if capture.endReason == "" {
			capture.endReason = "upstream_stream_read_failed"
		}
		if headersWritten {
			return capture, true, err
		}
		return capture, false, err
	}
}

func inspectOpenAIChatStreamLine(line []byte, capture *streamCaptureState) {
	if capture == nil {
		return
	}
	text := strings.TrimSpace(string(line))
	if !strings.HasPrefix(text, "data:") {
		return
	}
	data := strings.TrimSpace(strings.TrimPrefix(text, "data:"))
	if data == "" {
		return
	}
	if strings.HasPrefix(data, "[DONE]") {
		capture.sawDone = true
		return
	}

	var envelope struct {
		Usage completionUsage `json:"usage"`
	}
	if err := json.Unmarshal([]byte(data), &envelope); err != nil {
		return
	}
	if envelope.Usage.TotalTokens > 0 || envelope.Usage.PromptTokens > 0 || envelope.Usage.CompletionTokens > 0 {
		capture.usage = envelope.Usage.normalized()
	}
}

func copyStreamingHeaders(dst http.Header, src http.Header) {
	contentType := strings.TrimSpace(src.Get("Content-Type"))
	if contentType == "" {
		contentType = "text/event-stream; charset=utf-8"
	}
	dst.Set("Content-Type", contentType)
	dst.Set("Cache-Control", "no-cache, no-transform")
	dst.Set("Connection", "keep-alive")
	dst.Set("X-Accel-Buffering", "no")
	for _, key := range []string{
		"X-Request-Id",
		"Openai-Processing-Ms",
		"Anthropic-Request-Id",
	} {
		if value := strings.TrimSpace(src.Get(key)); value != "" {
			dst.Set(key, value)
		}
	}
}
