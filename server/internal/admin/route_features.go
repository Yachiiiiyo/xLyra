package admin

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	routeengine "xlyra/server/internal/router"
)

type routeFeatureRequest struct {
	Protocol        string `json:"protocol"`
	InputTokens     *int   `json:"input_tokens"`
	HasImage        bool   `json:"has_image"`
	ReasoningEffort string `json:"reasoning_effort"`
	Time            string `json:"time"`
}

func routeFeatureRequestFromQuery(values url.Values) (routeFeatureRequest, error) {
	request := routeFeatureRequest{
		Protocol:        values.Get("protocol"),
		ReasoningEffort: values.Get("reasoning_effort"),
		Time:            values.Get("time"),
	}
	if raw := strings.TrimSpace(values.Get("has_image")); raw != "" {
		hasImage, err := strconv.ParseBool(raw)
		if err != nil {
			return request, fmt.Errorf("has_image must be a boolean")
		}
		request.HasImage = hasImage
	}
	if raw := strings.TrimSpace(values.Get("input_tokens")); raw != "" {
		tokens, err := strconv.Atoi(raw)
		if err != nil {
			return request, fmt.Errorf("input_tokens must be an integer")
		}
		request.InputTokens = &tokens
	}
	return request, nil
}

func (r routeFeatureRequest) features(location *time.Location) (func() routeengine.RuleFeatures, error) {
	features, err := routeengine.SampleRuleFeatures(routeengine.RuleSample{
		Protocol:        r.Protocol,
		InputTokens:     r.InputTokens,
		HasImage:        r.HasImage,
		ReasoningEffort: r.ReasoningEffort,
		Time:            r.Time,
	}, location)
	if err != nil {
		return nil, err
	}
	return func() routeengine.RuleFeatures { return features }, nil
}
