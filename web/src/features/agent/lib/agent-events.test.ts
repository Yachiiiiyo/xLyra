import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import {
  appendUserMessage,
  canForkFromMessage,
  canReconcileTimeline,
  decidePermission,
  extractEventText,
  extractTextChunk,
  replaceFromUserMessage,
  reduceAgentEvent,
  reconcileTimeline,
  runElapsedMs,
  settleRunningRuns,
  timelineFromTranscript,
  type AgentTimeline,
} from '@/features/agent/lib/agent-events'

// 计时断言需要可控的 Date.now()：Agent 用时是墙钟间隔，测试里用 fake timers 钉死时间
beforeEach(() => { vi.useFakeTimers() })
afterEach(() => { vi.useRealTimers() })

function reduceAll(events: Array<{ type: string; data: unknown }>, initial: AgentTimeline = []) {
  return events.reduce((timeline, event) => reduceAgentEvent(timeline, event), initial)
}

describe('extractEventText', () => {
  it('extracts text from strings and common keys', () => {
    expect(extractEventText('hello')).toBe('hello')
    expect(extractEventText({ text: 'a' })).toBe('a')
    expect(extractEventText({ delta: 'b' })).toBe('b')
    expect(extractEventText({ content: 'c' })).toBe('c')
    expect(extractEventText({ other: 1 })).toBe('')
    expect(extractEventText(null)).toBe('')
  })
})

describe('extractTextChunk', () => {
  it('保留纯空白的流式增量,有正文时行为与 extractEventText 一致', () => {
    expect(extractTextChunk({ delta: '\n\n' })).toBe('\n\n')
    expect(extractTextChunk({ delta: ' ' })).toBe(' ')
    expect(extractTextChunk('\n')).toBe('\n')
    expect(extractTextChunk({ text: 'a', delta: '\n' })).toBe('a')
    expect(extractTextChunk({ delta: '' })).toBe('')
    expect(extractTextChunk(null)).toBe('')
  })
})

describe('reduceAgentEvent', () => {
  it('流式正文里纯空白的增量(段落空行、换行)不能丢,否则 Markdown 实时渲染会糊成一坨', () => {
    const timeline = reduceAll([
      { type: 'text_delta', data: { delta: '## 标题' } },
      { type: 'text_delta', data: { delta: '\n\n' } },
      { type: 'text_delta', data: { delta: '- 项一' } },
      { type: 'text_delta', data: { delta: '\n' } },
      { type: 'text_delta', data: { delta: '- 项二' } },
      { type: 'text_delta', data: { delta: ' ' } },
      { type: 'text_delta', data: { delta: 'end' } },
    ])
    const item = timeline[0]
    expect(item?.kind).toBe('run')
    if (item?.kind !== 'run') return
    expect(item.run.finalText).toBe('## 标题\n\n- 项一\n- 项二 end')
    expect(item.run.steps).toHaveLength(1)
    expect(item.run.steps[0]?.detail).toBe('## 标题\n\n- 项一\n- 项二 end')
  })

  it('原样保留纯空格和空行组成的 Markdown 增量序列', () => {
    const chunks = ['###', ' ', '标题', '\n\n', '*', ' ', '**重点**', '\n\n', '---']
    const timeline = reduceAll(chunks.map((delta) => ({ type: 'text_delta', data: { delta } })))
    const item = timeline[0]
    expect(item?.kind).toBe('run')
    if (item?.kind !== 'run') return
    expect(item.run.finalText).toBe('### 标题\n\n* **重点**\n\n---')
    expect(item.run.steps[0]?.detail).toBe('### 标题\n\n* **重点**\n\n---')
  })

  it('accumulates assistant text into the active run', () => {
    const timeline = reduceAll([
      { type: 'message', data: { delta: '你好' } },
      { type: 'message', data: { delta: '，世界' } },
    ])
    expect(timeline).toHaveLength(1)
    const item = timeline[0]
    expect(item.kind).toBe('run')
    if (item.kind !== 'run') return
    expect(item.run.finalText).toBe('你好，世界')
    expect(item.run.status).toBe('running')
    // 连续文本合并为同一个 text step
    expect(item.run.steps).toHaveLength(1)
    expect(item.run.steps[0]).toMatchObject({ kind: 'text', detail: '你好，世界' })
  })

  it('interleaves text segments with tool steps in arrival order', () => {
    const timeline = reduceAll([
      { type: 'message', data: { delta: '先看下文件' } },
      { type: 'tool_call', data: { id: 'c1', tool: 'read_file', args: { path: '/a.ts' } } },
      { type: 'tool_result', data: { id: 'c1', output: 'ok' } },
      { type: 'message', data: { delta: '文件没问题' } },
      { type: 'agent_done', data: {} },
    ])
    const item = timeline[0]
    if (item.kind !== 'run') throw new Error('expected run')
    expect(item.run.finalText).toBe('先看下文件文件没问题')
    expect(item.run.steps.map((step) => step.kind)).toEqual(['text', 'tool', 'text'])
    expect(item.run.steps[0]?.detail).toBe('先看下文件')
    expect(item.run.steps[2]?.detail).toBe('文件没问题')
  })

  it('records the step position of permission requests', () => {
    const timeline = reduceAll([
      { type: 'message', data: { delta: '需要执行命令' } },
      { type: 'tool_call', data: { id: 'c1', tool: 'exec_command', args: { command: 'ls' } } },
      { type: 'escalation_request', data: { escalation: { escalation_id: 'esc-1', tool_name: 'exec_command', requested_command: ['ls'] } } },
    ])
    const item = timeline[0]
    if (item.kind !== 'run') throw new Error('expected run')
    expect(item.run.permissions[0]?.position).toBe(2)
  })

  it('groups tool calls as work steps and closes them on result', () => {
    const timeline = reduceAll([
      { type: 'tool_call', data: { id: 'c1', tool: 'read_file', args: { path: '/a.ts' } } },
      { type: 'tool_result', data: { id: 'c1', output: 'ok' } },
      { type: 'agent_done', data: {} },
    ])
    const item = timeline[0]
    if (item.kind !== 'run') throw new Error('expected run')
    expect(item.run.steps).toHaveLength(1)
    expect(item.run.steps[0].title).toBe('read_file')
    expect(item.run.steps[0].status).toBe('done')
    expect(item.run.steps[0].detail).toBe('ok')
    expect(item.run.status).toBe('done')
  })

  it('maps edit patches on new and backfilled tool steps', () => {
    const patch = '--- a\n+++ a\n@@ -1 +1 @@\n-a\n+b\n'
    const timeline = reduceAll([
      { type: 'tool_call', data: { tool_call: { id: 'edit-call', name: 'edit', raw_arguments: '{"path":"a"}' } } },
      { type: 'tool_result', data: { tool_result: { tool_call_id: 'edit-call', name: 'edit', details_patch: patch } } },
      { type: 'tool_result', data: { tool_result: { tool_call_id: 'orphan-call', name: 'edit', details_patch: patch } } },
    ])
    const item = timeline[0]
    if (item?.kind !== 'run') throw new Error('expected run')
    expect(item.run.steps[0]?.patch).toBe(patch)
    expect(item.run.steps[1]?.patch).toBe(patch)
  })

  it('uses user-send → completion wall-clock duration on completed runs', () => {
    // 用户消息在 t=1_000 发出，agent_done 在 t=3_500 收到：用时 = 2_500ms（墙钟间隔，
    // 与 runner 的 elapsed_ms 无关）
    vi.setSystemTime(1_000)
    const timeline = appendUserMessage([], '问题', 'message-1', 1_000)
    vi.setSystemTime(3_500)
    const completed = reduceAll([
      { type: 'agent_start', data: {} },
      { type: 'agent_done', data: {} },
    ], timeline)
    const item = completed[1]
    if (item.kind !== 'run') throw new Error('expected run')
    expect(item.run.startedAt).toBe(1_000)
    expect(item.run.elapsedMs).toBe(2_500)
  })

  it('maps runner wire events: nested tool_call/tool_result payloads and argument deltas', () => {
    const timeline = reduceAll([
      // Streaming argument chunks must not produce steps.
      { type: 'tool_call_start', data: { tool_call: { id: 'call_1', name: 'read_file' } } },
      { type: 'tool_call_delta', data: { tool_call_id: 'call_1', delta: '{"path":' } },
      { type: 'tool_call_delta', data: { tool_call_id: 'call_1', delta: '"/a.ts"}' } },
      // The completion event carries full arguments: backfill detail without duplicating the step.
      { type: 'tool_call', data: { tool_call: { id: 'call_1', name: 'read_file', raw_arguments: '{"path":"/a.ts"}' } } },
      { type: 'tool_result', data: { tool_result: { tool_call_id: 'call_1', name: 'read_file', output: 'file body', is_error: false } } },
      { type: 'agent_done', data: { result: { text: '读完了' } } },
    ])
    const item = timeline[0]
    if (item.kind !== 'run') throw new Error('expected run')
    expect(item.run.steps).toHaveLength(1)
    expect(item.run.steps[0]).toMatchObject({ title: 'read_file', status: 'done', detail: 'file body' })
    expect(item.run.steps[0].input).toBe('{"path":"/a.ts"}')
    expect(item.run.steps[0].output).toBe('file body')
    expect(item.run.status).toBe('done')
  })

  it('accumulates streaming tool arguments before the call is finalized', () => {
    const timeline = reduceAll([
      { type: 'tool_call_start', data: { tool_call: { id: 'c3', name: 'read_file' } } },
      { type: 'tool_call_delta', data: { tool_call_id: 'c3', delta: '{"path":' } },
      { type: 'tool_call_delta', data: { tool_call_id: 'c3', delta: '"/a.ts"}' } },
    ])
    const item = timeline[0]
    if (item.kind !== 'run') throw new Error('expected run')
    expect(item.run.steps[0]).toMatchObject({ input: '{"path":"/a.ts"}', argsDone: false, status: 'running' })
  })

  it('maps generated images from nested SSE tool results by tool_call_id', () => {
    const timeline = reduceAll([
      { type: 'tool_call', data: { tool_call: { id: 'image-call', name: 'image_generation', raw_arguments: '{}' } } },
      { type: 'tool_call', data: { tool_call: { id: 'other-call', name: 'read_file', raw_arguments: '{}' } } },
      { type: 'tool_result', data: { tool_result: { tool_call_id: 'image-call', name: 'image_generation', output: 'done', images: [{ path: 'images/a.png', mime: 'image/png', bytes: 12, model: 'gpt-image', site: 'site-a', alt: 'cat' }] } } },
    ])
    const item = timeline[0]
    if (item.kind !== 'run') throw new Error('expected run')
    expect(item.run.steps[0]?.images).toEqual([{ path: 'images/a.png', mime: 'image/png', bytes: 12, model: 'gpt-image', site: 'site-a', alt: 'cat' }])
    expect(item.run.steps[1]?.images).toBeUndefined()
  })

  it('marks tool errors from nested tool_result payloads', () => {
    const timeline = reduceAll([
      { type: 'tool_call_start', data: { tool_call: { id: 'c2', name: 'exec_command' } } },
      { type: 'tool_result', data: { tool_result: { tool_call_id: 'c2', name: 'exec_command', output: 'boom', is_error: true } } },
    ])
    const item = timeline[0]
    if (item.kind !== 'run') throw new Error('expected run')
    expect(item.run.steps[0]).toMatchObject({ title: 'exec_command', status: 'error', detail: 'boom' })
  })

  it('starts a new run after a user message', () => {
    let timeline = reduceAll([
      { type: 'message', data: 'first answer' },
      { type: 'agent_done', data: {} },
    ])
    timeline = appendUserMessage(timeline, 'second question')
    timeline = reduceAll([{ type: 'message', data: 'second answer' }], timeline)
    expect(timeline).toHaveLength(3)
    const last = timeline[2]
    if (last.kind !== 'run') throw new Error('expected run')
    expect(last.run.finalText).toBe('second answer')
  })

  it('settles a lingering running run when the next user message arrives', () => {
    // 终态事件丢失（连接提前断开）时 run 停在 running：下一条用户消息必须先落定它，
    // 否则计时会跨轮继续走
    let timeline = reduceAll([
      { type: 'agent_start', data: {} },
      { type: 'message', data: 'answer' },
    ], appendUserMessage([], '问题', 'message-1', 1_000))
    const stuck = timeline[1]
    if (stuck.kind !== 'run') throw new Error('expected run')
    expect(stuck.run.status).toBe('running')
    timeline = appendUserMessage(timeline, '追问', 'message-2', 60_000)
    const settled = timeline[1]
    if (settled.kind !== 'run') throw new Error('expected run')
    expect(settled.run.status).toBe('done')
    expect(settled.run.elapsedMs).toBeDefined()
    // 落定时间以落定时刻为准，不能越过新消息的时间
    expect(settled.run.endedAt).toBeLessThanOrEqual(60_000 + Date.now())
  })

  it('settleRunningRuns closes only the still-running runs', () => {
    // 第一轮：q1(t=1_000) → 回复 → 在 t=2_200 收到 done（用时 1_200）
    vi.setSystemTime(1_000)
    let timeline = appendUserMessage([], 'q1', 'm1', 1_000)
    timeline = reduceAll([{ type: 'message', data: 'first answer' }], timeline)
    vi.setSystemTime(2_200)
    timeline = reduceAgentEvent(timeline, { type: 'agent_done', data: {} })
    // 第二轮：q2 发出后，回复停留在 running（事件流中断）
    timeline = appendUserMessage(timeline, 'q2', 'm2', 10_000)
    timeline = reduceAll([{ type: 'message', data: 'second answer' }], timeline)
    const settled = settleRunningRuns(timeline)
    const runs = settled.filter((item) => item.kind === 'run')
    expect(runs[0]?.kind === 'run' && runs[0].run.elapsedMs).toBe(1_200)
    expect(runs[1]?.kind === 'run' && runs[1].run.status).toBe('done')
    expect(runs[1]?.kind === 'run' && runs[1].run.elapsedMs).toBeGreaterThanOrEqual(0)
  })

  it('continues elapsed time when an escalation-paused run resumes', () => {
    // 第一段：t=1_000 发消息，t=1_600 暂停（权限等待）：段一 = 600ms
    vi.setSystemTime(1_000)
    const initial = appendUserMessage([], '需要授权的操作', 'message-1', 1_000)
    vi.setSystemTime(1_600)
    const paused = reduceAll([
      { type: 'agent_start', data: {} },
      { type: 'escalation_request', data: { escalation: { escalation_id: 'esc-1', tool_name: 'exec_command', requested_path: '/tmp', resolved_path: '/tmp' } } },
      { type: 'agent_cancelled', data: {} },
    ], initial)
    const pausedRun = paused[1]
    if (pausedRun.kind !== 'run') throw new Error('expected paused run')
    expect(pausedRun.run.elapsedMs).toBe(600)
    const approved = paused.map((item) => item.kind === 'run'
      ? { ...item, run: { ...item.run, permissions: item.run.permissions.map((request) => ({ ...request, decision: 'allowed' as const })) } }
      : item)
    // 第二段：t=2_200 授权后恢复，t=2_700 完成：段二 = 500ms；总用时 = 600 + 500
    vi.setSystemTime(2_200)
    const resumed = reduceAgentEvent(approved, { type: 'agent_start', data: {} })
    expect(resumed).toHaveLength(2)
    const resumedRun = resumed[1]
    if (resumedRun.kind !== 'run') throw new Error('expected resumed run')
    expect(resumedRun.id).toBe(pausedRun.id)
    expect(resumedRun.run.startedAt).toBe(2_200)
    vi.setSystemTime(2_700)
    const completed = reduceAgentEvent(resumed, { type: 'agent_done', data: {} })
    const completedRun = completed[1]
    if (completedRun.kind !== 'run') throw new Error('expected completed run')
    expect(completedRun.run.elapsedMs).toBe(1_100)
  })

  it('truncates the timeline when replacing a user message', () => {
    const timeline = appendUserMessage(appendUserMessage([], '第一问', 'message-1'), '第二问', 'message-2')
    const replaced = replaceFromUserMessage(timeline, 'message-1', '改写后的问题')
    expect(replaced).toHaveLength(1)
    expect(replaced[0]).toMatchObject({ kind: 'user', id: 'message-1', messageId: 'message-1', text: '改写后的问题' })
  })

  it('rejects a stale transcript whose edited user message no longer matches', () => {
    const current = appendUserMessage([], '改写后的问题', 'message-1', 1_000)
    const stale = appendUserMessage([], '原始问题', 'message-1', 1_000)
    expect(canReconcileTimeline(current, stale)).toBe(false)
  })

  it('preserves live elapsed time when reconciling the completed transcript', () => {
    // 实时用时在 t=3_500 收到 agent_done 时固定为 2_500（t=1_000 发消息）
    vi.setSystemTime(1_000)
    let current = reduceAll([
      { type: 'agent_start', data: {} },
    ], appendUserMessage([], '问题', 'message-1', 1_000))
    vi.setSystemTime(3_500)
    current = reduceAgentEvent(current, { type: 'agent_done', data: {} })
    const transcript = timelineFromTranscript([
      { type: 'message', timestamp: '1970-01-01T00:00:01.000Z', message_id: 'message-1', message: { role: 'user', content: '问题' } },
      { type: 'message', timestamp: '1970-01-01T00:00:20.000Z', message: { role: 'assistant', content: '回答' } },
    ])
    const reconciled = reconcileTimeline(current, transcript)
    const run = reconciled[1]
    if (run.kind !== 'run') throw new Error('expected run')
    expect(run.run.elapsedMs).toBe(2_500)
  })

  it('collects permission requests and resolves them', () => {
    const timeline = reduceAll([
      { type: 'permission_request', data: { request_id: 'p1', tool: 'bash', input: 'rm -rf /tmp/x' } },
      { type: 'permission_result', data: { request_id: 'p1', decision: 'allow' } },
    ])
    const item = timeline[0]
    if (item.kind !== 'run') throw new Error('expected run')
    expect(item.run.permissions).toHaveLength(1)
    expect(item.run.permissions[0].tool).toBe('bash')
    expect(item.run.permissions[0].decision).toBe('allowed')
  })

  it('maps live escalation_request events (nested payload) to pending permission cards', () => {
    const timeline = reduceAll([
      {
        type: 'escalation_request',
        data: {
          escalation: {
            escalation_id: 'esc-1',
            requested_path: '~/secrets',
            resolved_path: '/Users/x/secrets',
            tool_name: 'read_file',
            resource_type: 'path',
            workdir: '/workspace',
          },
        },
      },
    ])
    const item = timeline[0]
    if (item.kind !== 'run') throw new Error('expected run')
    expect(item.run.permissions).toHaveLength(1)
    expect(item.run.permissions[0]).toMatchObject({
      id: 'esc-1',
      tool: 'read_file',
      detail: '~/secrets',
      resolvedPath: '/Users/x/secrets',
    })
    expect(item.run.permissions[0].decision).toBeUndefined()
  })

  it('maps command escalation requests with joined command detail', () => {
    const timeline = reduceAll([
      {
        type: 'escalation_request',
        data: {
          escalation: {
            escalation_id: 'esc-2',
            requested_path: 'ls -la',
            resolved_path: 'capability://exec_command',
            tool_name: 'exec_command',
            resource_type: 'command',
            requested_command: ['ls', '-la'],
            workdir: '/workspace',
          },
        },
      },
    ])
    const item = timeline[0]
    if (item.kind !== 'run') throw new Error('expected run')
    expect(item.run.permissions[0].detail).toBe('ls -la')
    expect(item.run.permissions[0].resolvedPath).toBe('capability://exec_command')
  })

  it('records terminal error and cancellation messages', () => {
    const failed = reduceAll([
      { type: 'message', data: 'partial' },
      { type: 'agent_error', data: { message: '模型返回错误' } },
    ])
    const failedRun = failed[0]
    if (failedRun.kind !== 'run') throw new Error('expected failed run')
    expect(failedRun.run.status).toBe('error')
    expect(failedRun.run.errorMessage).toBe('模型返回错误')

    const cancelled = reduceAll([
      { type: 'message', data: 'partial' },
      { type: 'agent_cancelled', data: { message: '用户停止了任务' } },
    ])
    const cancelledRun = cancelled[0]
    if (cancelledRun.kind !== 'run') throw new Error('expected cancelled run')
    expect(cancelledRun.run.errorMessage).toBe('用户停止了任务')
  })

  it('denies unresolved permissions when a run errors or is cancelled', () => {
    const events = [
      { type: 'permission_request', data: { request_id: 'p1', tool: 'bash', input: 'ls' } },
      { type: 'permission_request', data: { request_id: 'p2', tool: 'read', input: '/tmp/a' } },
      { type: 'permission_result', data: { request_id: 'p2', decision: 'allow' } },
    ]
    const cancelled = reduceAll([...events, { type: 'agent_cancelled', data: {} }])
    const cancelledRun = cancelled[0]
    if (cancelledRun.kind !== 'run') throw new Error('expected cancelled run')
    expect(cancelledRun.run.permissions.map((request) => request.decision)).toEqual(['denied', 'allowed'])

    const failed = reduceAll([...events, { type: 'agent_error', data: {} }])
    const failedRun = failed[0]
    if (failedRun.kind !== 'run') throw new Error('expected failed run')
    expect(failedRun.run.permissions.map((request) => request.decision)).toEqual(['denied', 'allowed'])
  })

  it('does not reopen a cancelled run with unresolved permissions for a new message', () => {
    let timeline = reduceAll([
      { type: 'escalation_request', data: { escalation: { escalation_id: 'esc-1', requested_path: '/tmp/a' } } },
      { type: 'agent_cancelled', data: {} },
    ], appendUserMessage([], '第一问', 'message-1', 1_000))
    timeline = appendUserMessage(timeline, '第二问', 'message-2', 2_000)
    timeline = reduceAll([
      { type: 'agent_start', data: {} },
      { type: 'message', data: '新的回答' },
      { type: 'agent_done', data: {} },
    ], timeline)
    expect(timeline).toHaveLength(4)
    const oldRun = timeline[1]
    const newRun = timeline[3]
    if (oldRun.kind !== 'run' || newRun.kind !== 'run') throw new Error('expected runs')
    expect(oldRun.run.status).toBe('cancelled')
    expect(oldRun.run.finalText).toBe('')
    expect(newRun.run.status).toBe('done')
    expect(newRun.run.finalText).toBe('新的回答')
  })

  it('preserves the complete bash command and note on approval requests', () => {
    const command = 'printf "first line\\nsecond line"\nfind /tmp -name "*.log"'
    const timeline = reduceAll([
      { type: 'escalation_request', data: { escalation: {
        escalation_id: 'esc-bash',
        tool_name: 'bash',
        requested_command: [command],
        resolved_path: 'capability://exec_command',
        note: '工作目录：/workspace',
      } } },
    ])
    const item = timeline[0]
    if (item.kind !== 'run') throw new Error('expected run')
    expect(item.run.permissions[0]).toMatchObject({ detail: command, note: '工作目录：/workspace' })
  })

  it('closes open steps on cancel', () => {
    const timeline = reduceAll([
      { type: 'tool_call', data: { name: 'bash' } },
      { type: 'agent_cancelled', data: {} },
    ])
    const item = timeline[0]
    if (item.kind !== 'run') throw new Error('expected run')
    expect(item.run.status).toBe('cancelled')
    expect(item.run.steps[0].status).toBe('done')
  })
})

describe('canForkFromMessage', () => {
  it('需要这一轮对应的用户消息 id，且会话不在运行中', () => {
    expect(canForkFromMessage('message-1', false)).toBe(true)
    expect(canForkFromMessage(undefined, false)).toBe(false)
    expect(canForkFromMessage('', false)).toBe(false)
    expect(canForkFromMessage(null, false)).toBe(false)
    expect(canForkFromMessage('message-1', true)).toBe(false)
    expect(canForkFromMessage(undefined, true)).toBe(false)
  })
})

describe('timelineFromTranscript', () => {
  it('restores user attachments from the persisted transcript', () => {
    const timeline = timelineFromTranscript([
      {
        type: 'message',
        message_id: 'message-attachment',
        timestamp: '2026-09-03T00:00:00.000Z',
        message: {
          role: 'user',
          content: '请查看这个文件',
          attachments: [{
            name: 'report.pdf',
            mime_type: 'application/pdf',
            data_url: 'data:application/pdf;base64,AA==',
          }],
        },
      },
    ])
    expect(timeline[0]).toMatchObject({
      kind: 'user',
      text: '请查看这个文件',
      attachments: [{ name: 'report.pdf', mimeType: 'application/pdf', dataURL: 'data:application/pdf;base64,AA==' }],
    })
  })

  it('keeps attachments when replacing a user message for replay', () => {
    const initial = timelineFromTranscript([{
      type: 'message',
      message_id: 'message-attachment',
      message: {
        role: 'user',
        content: '原始问题',
        attachments: [{ name: 'report.pdf', mime_type: 'application/pdf', data_url: 'data:application/pdf;base64,AA==' }],
      },
    }])
    const replaced = replaceFromUserMessage(initial, 'message-attachment', '重放问题')
    expect(replaced[0]).toMatchObject({
      kind: 'user',
      text: '重放问题',
      attachments: [{ name: 'report.pdf', mimeType: 'application/pdf' }],
    })
  })

  it('maps user message references from the transcript', () => {
    const timeline = timelineFromTranscript([
      {
        type: 'message',
        message_id: 'message-ref',
        message: { role: 'user', content: '结合那个会话看看' },
        references: [
          { session_id: '01234567-89ab-cdef-0123-456789abcdef', title: '部署问题' },
          { session_id: 'fedcba98-7654-3210-fedc-ba9876543210' },
          { title: '缺 session_id 的条目被丢弃' },
        ],
      },
    ])
    expect(timeline[0]).toMatchObject({
      kind: 'user',
      references: [
        { sessionId: '01234567-89ab-cdef-0123-456789abcdef', title: '部署问题' },
        { sessionId: 'fedcba98-7654-3210-fedc-ba9876543210', title: '' },
      ],
    })
  })

  it('maps references nested under message (the backend shape)', () => {
    const timeline = timelineFromTranscript([
      {
        type: 'message',
        message_id: 'message-ref-nested',
        message: { role: 'user', content: '看看另一个会话', references: [{ session_id: '01234567-89ab-cdef-0123-456789abcdef', title: '部署问题' }] },
      },
    ])
    expect(timeline[0]).toMatchObject({
      kind: 'user',
      references: [{ sessionId: '01234567-89ab-cdef-0123-456789abcdef', title: '部署问题' }],
    })
  })

  it('keeps references when appending a live user message', () => {
    const timeline = appendUserMessage([], '问题', 'message-1', 1_000, undefined, [{ sessionId: 'session-a', title: '会话 A' }])
    expect(timeline[0]).toMatchObject({ kind: 'user', references: [{ sessionId: 'session-a', title: '会话 A' }] })
    // 无引用时不落字段
    expect(appendUserMessage([], '问题')[0]).not.toHaveProperty('references')
  })

  it('preserves references when replacing a user message for replay', () => {
    const initial = timelineFromTranscript([{
      type: 'message',
      message_id: 'message-ref',
      message: { role: 'user', content: '原始问题' },
      references: [{ session_id: 'session-a', title: '会话 A' }],
    }])
    // 未显式传 references：沿用原消息的引用
    const preserved = replaceFromUserMessage(initial, 'message-ref', '重放问题')
    expect(preserved[0]).toMatchObject({ kind: 'user', references: [{ sessionId: 'session-a', title: '会话 A' }] })
    // 显式传空数组：编辑态移除了全部引用
    const removed = replaceFromUserMessage(initial, 'message-ref', '重放问题', undefined, [])
    expect(removed[0]).not.toHaveProperty('references')
    // 显式传新引用：覆盖原消息的引用
    const replaced = replaceFromUserMessage(initial, 'message-ref', '重放问题', undefined, [{ sessionId: 'session-b', title: '会话 B' }])
    expect(replaced[0]).toMatchObject({ references: [{ sessionId: 'session-b', title: '会话 B' }] })
  })

  it('maps transcript entries to a closed timeline', () => {
    const timeline = timelineFromTranscript([
      { role: 'user', content: '问题' },
      { role: 'assistant', content: '回答' },
      { role: 'tool', type: 'tool_call', payload: { name: 'read_file' } },
    ])
    expect(timeline[0]).toMatchObject({ kind: 'user', text: '问题' })
    const run = timeline[1]
    if (run.kind !== 'run') throw new Error('expected run')
    expect(run.run.finalText).toBe('回答')
    expect(run.run.steps.map((step) => step.kind)).toEqual(['text', 'tool'])
    expect(run.run.steps[1].title).toBe('read_file')
    expect(run.run.status).toBe('done')
  })

  it('parses runner transcript envelope (type=message with nested ChatMessage)', () => {
    const timeline = timelineFromTranscript([
      { type: 'message', message: { role: 'user', content: '帮我看下 a.ts' } },
      {
        type: 'message',
        message: {
          role: 'assistant',
          content: '',
          thinking: '先读文件',
          tool_calls: [{ id: 'call_1', name: 'read_file', raw_arguments: '{"path":"/a.ts"}' }],
        },
      },
      { type: 'message', message: { role: 'tool', tool_call_id: 'call_1', name: 'read_file', content: 'file body' } },
      { type: 'message', message: { role: 'assistant', content: '文件没问题' } },
    ])
    expect(timeline[0]).toMatchObject({ kind: 'user', text: '帮我看下 a.ts' })
    const run = timeline[1]
    if (run.kind !== 'run') throw new Error('expected run')
    expect(run.run.finalText).toBe('文件没问题')
    // thinking 不进时间线，只有 tool step + text step，按到达顺序交错
    expect(run.run.steps.map((step) => step.kind)).toEqual(['tool', 'text'])
    const tool = run.run.steps.find((step) => step.kind === 'tool')
    expect(tool?.title).toBe('read_file')
    expect(tool?.detail).toBe('file body')
    expect(tool?.status).toBe('done')
    expect(run.run.status).toBe('done')
  })

  it('restores generated images on the matching transcript tool step', () => {
    const timeline = timelineFromTranscript([
      { type: 'message', message: { role: 'assistant', tool_calls: [{ id: 'image-call', name: 'image_generation', raw_arguments: '{}' }] } },
      { type: 'message', message: { role: 'tool', tool_call_id: 'image-call', name: 'image_generation', content: 'done', images: [{ path: 'images/a.png', mime: 'image/png', bytes: 12 }] } },
    ])
    const run = timeline[0]
    if (run?.kind !== 'run') throw new Error('expected run')
    expect(run.run.steps[0]?.images).toEqual([{ path: 'images/a.png', mime: 'image/png', bytes: 12 }])
  })

  it('restores edit patches from transcript tool messages', () => {
    const patch = '--- a\n+++ a\n@@ -1 +1 @@\n-a\n+b\n'
    const timeline = timelineFromTranscript([
      { type: 'message', message: { role: 'assistant', tool_calls: [{ id: 'edit-call', name: 'edit', raw_arguments: '{"path":"a"}' }] } },
      { type: 'message', message: { role: 'tool', tool_call_id: 'edit-call', name: 'edit', content: 'done', details_patch: patch } },
    ])
    const run = timeline[0]
    if (run?.kind !== 'run') throw new Error('expected run')
    expect(run.run.steps[0]?.patch).toBe(patch)
  })

  it('restores text before tool calls within one assistant message', () => {
    const timeline = timelineFromTranscript([
      { type: 'message', message: { role: 'user', content: 'q' } },
      {
        type: 'message',
        message: {
          role: 'assistant',
          content: '我先读文件',
          tool_calls: [{ id: 'c1', name: 'read_file', raw_arguments: '{}' }],
        },
      },
      { type: 'message', message: { role: 'tool', tool_call_id: 'c1', name: 'read_file', content: 'body' } },
      { type: 'message', message: { role: 'assistant', content: '看完了' } },
    ])
    const run = timeline[1]
    if (run.kind !== 'run') throw new Error('expected run')
    expect(run.run.steps.map((step) => [step.kind, step.detail])).toEqual([
      ['text', '我先读文件'],
      ['tool', 'body'],
      ['text', '看完了'],
    ])
  })

  it('marks historical tool errors and renders compaction/escalation entries', () => {
    const timeline = timelineFromTranscript([
      { type: 'message', message: { role: 'user', content: '跑一下' } },
      {
        type: 'message',
        message: { role: 'assistant', content: '', tool_calls: [{ id: 'c9', name: 'bash', raw_arguments: '{"cmd":"ls"}' }] },
      },
      { type: 'message', message: { role: 'tool', tool_call_id: 'c9', content: 'boom', is_error: true } },
      { type: 'compaction', summary: '前文摘要' },
      {
        type: 'escalation',
        escalation_id: 'e1',
        tool_name: 'bash',
        requested_command: ['rm', '-rf', '/tmp/x'],
        resolved_path: 'capability://exec_command',
        granted: false,
      },
      {
        type: 'escalation',
        escalation_id: 'e2',
        tool_name: 'read_file',
        requested_path: '~/secrets',
        resolved_path: '/Users/x/secrets',
        granted: null,
      },
    ])
    const run = timeline[1]
    if (run.kind !== 'run') throw new Error('expected run')
    expect(run.run.steps.find((step) => step.kind === 'tool')?.status).toBe('error')
    // 压缩条目先收束回复 run，再开独立的压缩 run；后续提权也挂在该 run 上
    const compactRun = timeline[2]
    if (compactRun?.kind !== 'run') throw new Error('expected compact run')
    expect(compactRun.run.steps.find((step) => step.kind === 'status')).toMatchObject({ title: 'compacted', detail: undefined })
    expect(compactRun.run.permissions[0]).toMatchObject({ id: 'e1', tool: 'bash', detail: 'rm -rf /tmp/x', decision: 'denied' })
    // Closing a historical run with an undecided escalation denies the stale request so it is no longer interactive.
    expect(compactRun.run.permissions[1]).toMatchObject({ id: 'e2', tool: 'read_file', resolvedPath: '/Users/x/secrets', decision: 'denied' })
  })

  it('downgrades legacy interrupted seal receipts to neutral when an escalation paused the run', () => {
    const timeline = timelineFromTranscript([
      { type: 'message', message: { role: 'user', content: '克隆仓库' } },
      {
        type: 'message',
        message: { role: 'assistant', content: '', tool_calls: [{ id: 'c1', name: 'exec_command', raw_arguments: '{"command":["git","clone"]}' }] },
      },
      { type: 'escalation', escalation_id: 'e1', tool_name: 'exec_command', requested_command: ['git', 'clone'], resolved_path: 'capability://exec_command', granted: true },
      // Error receipts written by older versions during an escalation pause must not be marked failed.
      { type: 'message', message: { role: 'tool', tool_call_id: 'c1', name: 'exec_command', content: '操作已被中断，工具未执行完成。', is_error: true } },
    ])
    const run = timeline[1]
    if (run.kind !== 'run') throw new Error('expected run')
    const step = run.run.steps.find((s) => s.kind === 'tool')
    expect(step?.status).toBe('done')
    expect(step?.detail).toBe('等待用户授权，工具暂停执行。')
    // A plain cancellation without escalation still renders as failed.
    const cancelled = timelineFromTranscript([
      { type: 'message', message: { role: 'user', content: '跑一下' } },
      {
        type: 'message',
        message: { role: 'assistant', content: '', tool_calls: [{ id: 'c2', name: 'read', raw_arguments: '{}' }] },
      },
      { type: 'message', message: { role: 'tool', tool_call_id: 'c2', name: 'read', content: '操作已被中断，工具未执行完成。', is_error: true } },
    ])
    const cancelledRun = cancelled[1]
    if (cancelledRun.kind !== 'run') throw new Error('expected run')
    expect(cancelledRun.run.steps.find((s) => s.kind === 'tool')?.status).toBe('error')
  })

  it('multi-turn transcript splits runs at user messages', () => {    const timeline = timelineFromTranscript([
      { type: 'message', message: { role: 'user', content: '第一问' } },
      { type: 'message', message: { role: 'assistant', content: '第一答' } },
      { type: 'message', message: { role: 'user', content: '第二问' } },
      { type: 'message', message: { role: 'assistant', content: '第二答' } },
    ])
    expect(timeline).toHaveLength(4)
    const first = timeline[1]
    const second = timeline[3]
    if (first.kind !== 'run' || second.kind !== 'run') throw new Error('expected runs')
    expect(first.run.finalText).toBe('第一答')
    expect(second.run.finalText).toBe('第二答')
  })

  it('derives stable run timing and preserves transcript message ids', () => {
    const timeline = timelineFromTranscript([
      { type: 'message', message_id: 'message-1', timestamp: '2026-09-03T00:00:00.000Z', message: { role: 'user', content: '第一问' } },
      { type: 'message', timestamp: '2026-09-03T00:00:02.500Z', message: { role: 'assistant', content: '第一答' } },
    ])
    expect(timeline[0]).toMatchObject({ kind: 'user', messageId: 'message-1', id: 'message-1', createdAt: Date.parse('2026-09-03T00:00:00.000Z') })
    const run = timeline[1]
    if (run.kind !== 'run') throw new Error('expected run')
    expect(run.run.startedAt).toBe(Date.parse('2026-09-03T00:00:00.000Z'))
    expect(run.run.elapsedMs).toBe(2_500)
  })

  it('uses timestamps from legacy flat entries for user messages and run duration', () => {
    const timeline = timelineFromTranscript([
      { role: 'user', message_id: 'message-legacy', content: '第一问', timestamp: '2026-09-03T00:00:00.000Z' },
      { role: 'assistant', content: '第一答', timestamp: '2026-09-03T00:00:02.500Z' },
    ])
    expect(timeline[0]).toMatchObject({ createdAt: Date.parse('2026-09-03T00:00:00.000Z'), messageId: 'message-legacy' })
    const run = timeline[1]
    if (run.kind !== 'run') throw new Error('expected run')
    expect(run.run.elapsedMs).toBe(2_500)
  })

  it('excludes the idle gap before the next user message from run duration', () => {
    // 第一轮 0~2.5s 结束，用户 10 分钟后才发第二问：第一轮的用时必须是 2.5s，
    // 而不是「从第一问到第二问」的 10 分钟
    const timeline = timelineFromTranscript([
      { type: 'message', message_id: 'message-1', timestamp: '2026-09-03T00:00:00.000Z', message: { role: 'user', content: '第一问' } },
      { type: 'message', timestamp: '2026-09-03T00:00:02.500Z', message: { role: 'assistant', content: '第一答' } },
      { type: 'message', message_id: 'message-2', timestamp: '2026-09-03T00:10:00.000Z', message: { role: 'user', content: '第二问' } },
      { type: 'message', timestamp: '2026-09-03T00:10:01.000Z', message: { role: 'assistant', content: '第二答' } },
    ])
    const first = timeline[1]
    if (first.kind !== 'run') throw new Error('expected run')
    expect(first.run.endedAt).toBe(Date.parse('2026-09-03T00:00:02.500Z'))
    expect(first.run.elapsedMs).toBe(2_500)
  })
})

describe('stall/budget 提醒', () => {
  it('stall_detected/budget_notice 不进时间线（内部机制不对用户展示）', () => {
    const timeline = reduceAll([
      { type: 'tool_call', data: { id: 'c1', tool: 'read_file', args: { path: '/a.ts' } } },
      { type: 'stall_detected', data: { notice: '检测到重复调用 read_file', repeated_tool: 'read_file' } },
      { type: 'budget_notice', data: { notice: '已使用 50% 步数', step: 100, max_steps: 200 } },
      { type: 'message', data: { delta: '继续处理' } },
    ])
    const item = timeline[0]
    if (item.kind !== 'run') throw new Error('expected run')
    expect(item.run.steps.map((step) => step.kind)).toEqual(['tool', 'text'])
    expect(item.run.finalText).toBe('继续处理')
  })

  it('转录里 name=agent_notice 的 user 消息被忽略且不结束 run', () => {
    const timeline = timelineFromTranscript([
      { type: 'message', message: { role: 'user', content: '问题' } },
      { type: 'message', message: { role: 'assistant', content: '先做一步', tool_calls: [{ id: 'c1', name: 'read_file', raw_arguments: '{}' }] } },
      { type: 'message', message: { role: 'tool', tool_call_id: 'c1', name: 'read_file', content: 'ok' } },
      { type: 'message', message: { role: 'user', name: 'agent_notice', content: '检测到停滞' } },
      { type: 'message', message: { role: 'assistant', content: '继续回答' } },
    ])
    // 只有一条真实用户消息
    expect(timeline.filter((item) => item.kind === 'user')).toHaveLength(1)
    const run = timeline[1]
    if (run.kind !== 'run') throw new Error('expected run')
    expect(run.run.steps.map((step) => step.kind)).toEqual(['text', 'tool', 'text'])
    expect(run.run.finalText).toBe('先做一步继续回答')
    expect(run.run.status).toBe('done')
  })
})

describe('上下文压缩状态', () => {
  it('自动压缩：compacting → compacted 状态步骤落定（只显示状态文本）', () => {
    const timeline = reduceAll([
      { type: 'tool_call', data: { id: 'c1', tool: 'read_file', args: {} } },
      { type: 'context_compacting', data: {} },
      { type: 'context_compacted', data: { compaction: { summary: '摘要', tokens_before: 180000, tokens_after: 30000 } } },
    ])
    const item = timeline[0]
    if (item.kind !== 'run') throw new Error('expected run')
    expect(item.run.steps.map((step) => [step.kind, step.title, step.status])).toEqual([
      ['tool', 'read_file', 'running'],
      ['status', 'compacted', 'done'],
    ])
    expect(item.run.steps[1]?.detail).toBeUndefined()
  })

  it('压缩失败（无 compaction 载荷）状态步骤落定为跳过', () => {
    const timeline = reduceAll([
      { type: 'context_compacting', data: {} },
      { type: 'context_compacted', data: {} },
    ])
    const item = timeline[0]
    if (item.kind !== 'run') throw new Error('expected run')
    expect(item.run.steps[0]).toMatchObject({ kind: 'status', title: 'compaction_skipped', status: 'done' })
  })

  it('手动压缩：残留的 running run 先落定，压缩状态独占新 run', () => {
    const timeline = reduceAll([
      { type: 'message', data: { delta: '上一轮回复' } },
    ])
    const compacting = reduceAll([{ type: 'context_compacting', data: { manual: true } }], timeline)
    expect(compacting).toHaveLength(2)
    const first = compacting[0]
    const second = compacting[1]
    if (first?.kind !== 'run' || second?.kind !== 'run') throw new Error('expected runs')
    // 上一轮 run 被收束为 done，压缩状态在新 run 里
    expect(first.run.status).toBe('done')
    expect(second.run.status).toBe('running')
    expect(second.run.steps[0]).toMatchObject({ kind: 'status', title: 'compacting_manual', status: 'running' })
    expect(first.run.steps.some((step) => step.kind === 'status')).toBe(false)
  })

  it('转录里的 compaction 条目回放为独立的顶层压缩 run（不进上一轮回复）', () => {
    const timeline = timelineFromTranscript([
      { type: 'message', message: { role: 'user', content: '问题' } },
      { type: 'message', message: { role: 'assistant', content: '回答' } },
      { type: 'compaction', summary: '前文摘要', tokens_before: 150000, tokens_after: 20000 },
    ])
    expect(timeline).toHaveLength(3)
    const replyRun = timeline[1]
    const compactRun = timeline[2]
    if (replyRun?.kind !== 'run' || compactRun?.kind !== 'run') throw new Error('expected runs')
    // 回复 run 不含压缩状态；压缩 run 只有一个已压缩状态步骤
    expect(replyRun.run.steps.some((s) => s.kind === 'status')).toBe(false)
    expect(compactRun.run.steps).toHaveLength(1)
    expect(compactRun.run.steps[0]).toMatchObject({ title: 'compacted', status: 'done', detail: undefined })
  })
})

describe('审批等待期间的计时', () => {
  const lastRunOf = (timeline: AgentTimeline) => {
    const item = timeline[timeline.length - 1]
    if (item?.kind !== 'run') throw new Error('no run')
    return item.run
  }

  it('等待审批期间用时冻结,审批后继续累加,收尾时不含等待时长', () => {
    vi.setSystemTime(0)
    let timeline = reduceAll([{ type: 'agent_start', data: {} }])
    vi.setSystemTime(10_000)
    timeline = reduceAgentEvent(timeline, { type: 'escalation_request', data: { escalation: { escalation_id: 'e1', tool_name: 'write', requested_path: 'a.txt' } } })
    expect(runElapsedMs(lastRunOf(timeline), 10_000)).toBe(10_000)
    // 用户 30 秒后才点:用时仍停在 10s
    expect(runElapsedMs(lastRunOf(timeline), 40_000)).toBe(10_000)
    vi.setSystemTime(40_000)
    timeline = decidePermission(timeline, 'e1', 'allowed')
    expect(runElapsedMs(lastRunOf(timeline), 40_000)).toBe(10_000)
    expect(runElapsedMs(lastRunOf(timeline), 45_000)).toBe(15_000)
    vi.setSystemTime(47_000)
    timeline = reduceAgentEvent(timeline, { type: 'agent_done', data: {} })
    expect(lastRunOf(timeline).elapsedMs).toBe(17_000)
  })

  it('乐观更新之后再收到服务端 permission_result 是幂等的(不重复计入等待时长)', () => {
    vi.setSystemTime(0)
    let timeline = reduceAll([{ type: 'agent_start', data: {} }])
    vi.setSystemTime(5_000)
    timeline = reduceAgentEvent(timeline, { type: 'escalation_request', data: { escalation: { escalation_id: 'e1', tool_name: 'write', requested_path: 'a.txt' } } })
    vi.setSystemTime(20_000)
    timeline = decidePermission(timeline, 'e1', 'allowed')
    vi.setSystemTime(21_000)
    timeline = reduceAgentEvent(timeline, { type: 'permission_result', data: { request_id: 'e1', allowed: true } })
    const run = lastRunOf(timeline)
    expect(run.permissions).toHaveLength(1)
    expect(run.permissions[0]?.decision).toBe('allowed')
    expect(run.pausedMs).toBe(15_000)
    expect(runElapsedMs(run, 21_000)).toBe(6_000)
  })

  it('多条权限请求:全部处理完才恢复计时;中途取消时未决的等待也不计入', () => {
    vi.setSystemTime(0)
    let timeline = reduceAll([{ type: 'agent_start', data: {} }])
    vi.setSystemTime(2_000)
    timeline = reduceAgentEvent(timeline, { type: 'escalation_request', data: { escalation: { escalation_id: 'e1', tool_name: 'write', requested_path: 'a.txt' } } })
    timeline = reduceAgentEvent(timeline, { type: 'escalation_request', data: { escalation: { escalation_id: 'e2', tool_name: 'write', requested_path: 'b.txt' } } })
    vi.setSystemTime(8_000)
    timeline = decidePermission(timeline, 'e1', 'allowed')
    expect(runElapsedMs(lastRunOf(timeline), 20_000)).toBe(2_000)
    vi.setSystemTime(12_000)
    timeline = reduceAgentEvent(timeline, { type: 'agent_cancelled', data: {} })
    expect(lastRunOf(timeline).elapsedMs).toBe(2_000)
  })
})

describe('会话内允许与自动放行', () => {
  const lastRunOf = (timeline: AgentTimeline) => {
    const item = timeline[timeline.length - 1]
    if (item?.kind !== 'run') throw new Error('no run')
    return item.run
  }

  it('会话内允许的乐观更新立刻标记 scope,并结算这段等待', () => {
    vi.setSystemTime(0)
    let timeline = reduceAll([{ type: 'agent_start', data: {} }])
    vi.setSystemTime(4_000)
    timeline = reduceAgentEvent(timeline, { type: 'escalation_request', data: { escalation: { escalation_id: 'e1', tool_name: 'write', requested_path: 'a.txt' } } })
    vi.setSystemTime(9_000)
    timeline = decidePermission(timeline, 'e1', 'allowed', { scope: 'session' })
    const run = lastRunOf(timeline)
    expect(run.permissions[0]).toMatchObject({ decision: 'allowed', scope: 'session' })
    expect(run.pausedMs).toBe(5_000)
    expect(runElapsedMs(run, 9_000)).toBe(4_000)
  })

  it('拒绝时不记录会话内允许', () => {
    let timeline = reduceAll([
      { type: 'agent_start', data: {} },
      { type: 'escalation_request', data: { escalation: { escalation_id: 'e1', tool_name: 'write' } } },
    ])
    timeline = decidePermission(timeline, 'e1', 'denied', { scope: 'session' })
    expect(lastRunOf(timeline).permissions[0]).toMatchObject({ decision: 'denied' })
    expect(lastRunOf(timeline).permissions[0]?.scope).toBeUndefined()
  })

  it('自动放行的 permission_result 标记 auto,等待时长只扣一次', () => {
    vi.setSystemTime(0)
    let timeline = reduceAll([{ type: 'agent_start', data: {} }])
    vi.setSystemTime(3_000)
    timeline = reduceAgentEvent(timeline, { type: 'escalation_request', data: { escalation: { escalation_id: 'e1', tool_name: 'write' } } })
    // 自动放行紧跟着到达:卡片刚出现就已决
    timeline = reduceAgentEvent(timeline, { type: 'permission_result', data: { request_id: 'e1', allowed: true, auto: true } })
    const run = lastRunOf(timeline)
    expect(run.permissions[0]).toMatchObject({ decision: 'allowed', auto: true, scope: 'session' })
    expect(run.pendingSince).toBeUndefined()
    // 重复的重放事件不应再次扣减等待时长
    timeline = reduceAgentEvent(timeline, { type: 'permission_result', data: { request_id: 'e1', allowed: true, auto: true } })
    expect(lastRunOf(timeline).pausedMs).toBe(0)
    expect(runElapsedMs(lastRunOf(timeline), 8_000)).toBe(8_000)
  })

  it('替我审批自动放行记录理由且不带会话内 scope,重复事件保持幂等', () => {
    vi.setSystemTime(0)
    let timeline = reduceAll([{ type: 'agent_start', data: {} }])
    vi.setSystemTime(3_000)
    timeline = reduceAgentEvent(timeline, { type: 'escalation_request', data: { escalation: { escalation_id: 'e1', tool_name: 'write' } } })
    const result = { type: 'permission_result', data: { request_id: 'e1', allowed: true, auto: true, reason: '仅写入工作区内的文件' } }
    timeline = reduceAgentEvent(timeline, result)
    timeline = reduceAgentEvent(timeline, result)
    const run = lastRunOf(timeline)
    expect(run.permissions).toHaveLength(1)
    expect(run.permissions[0]).toMatchObject({ decision: 'allowed', auto: true, reason: '仅写入工作区内的文件' })
    expect(run.permissions[0]?.scope).toBeUndefined()
    expect(run.pausedMs).toBe(0)
    expect(run.pendingSince).toBeUndefined()
  })

  it('替我审批自动拒绝记录理由且不带 scope,重复事件保持幂等', () => {
    vi.setSystemTime(0)
    let timeline = reduceAll([{ type: 'agent_start', data: {} }])
    vi.setSystemTime(3_000)
    timeline = reduceAgentEvent(timeline, { type: 'escalation_request', data: { escalation: { escalation_id: 'e1', tool_name: 'write' } } })
    const result = { type: 'permission_result', data: { request_id: 'e1', allowed: false, auto: true, reason: '目标路径在工作区外' } }
    timeline = reduceAgentEvent(timeline, result)
    timeline = reduceAgentEvent(timeline, result)
    const run = lastRunOf(timeline)
    expect(run.permissions).toHaveLength(1)
    expect(run.permissions[0]).toMatchObject({ decision: 'denied', auto: true, reason: '目标路径在工作区外' })
    expect(run.permissions[0]?.scope).toBeUndefined()
    expect(run.pausedMs).toBe(0)
    expect(run.pendingSince).toBeUndefined()
  })

  it('带理由的服务端结果清除乐观更新的会话内 scope,仍保持同一条权限', () => {
    vi.setSystemTime(0)
    let timeline = reduceAll([{ type: 'agent_start', data: {} }])
    vi.setSystemTime(2_000)
    timeline = reduceAgentEvent(timeline, { type: 'escalation_request', data: { escalation: { escalation_id: 'e1', tool_name: 'write' } } })
    vi.setSystemTime(5_000)
    timeline = decidePermission(timeline, 'e1', 'allowed', { scope: 'session' })
    vi.setSystemTime(6_000)
    timeline = reduceAgentEvent(timeline, { type: 'permission_result', data: { request_id: 'e1', allowed: true, auto: true, reason: '操作明确安全' } })
    const run = lastRunOf(timeline)
    expect(run.permissions).toHaveLength(1)
    expect(run.permissions[0]).toMatchObject({ decision: 'allowed', auto: true, reason: '操作明确安全' })
    expect(run.permissions[0]?.scope).toBeUndefined()
    expect(run.pausedMs).toBe(3_000)
    expect(runElapsedMs(run, 6_000)).toBe(3_000)
  })

  it('用户先乐观更新、随后收到带 auto 的服务端结果时仍是同一条权限且幂等', () => {
    vi.setSystemTime(0)
    let timeline = reduceAll([{ type: 'agent_start', data: {} }])
    vi.setSystemTime(2_000)
    timeline = reduceAgentEvent(timeline, { type: 'escalation_request', data: { escalation: { escalation_id: 'e1', tool_name: 'write' } } })
    vi.setSystemTime(5_000)
    timeline = decidePermission(timeline, 'e1', 'allowed', { scope: 'session' })
    vi.setSystemTime(6_000)
    timeline = reduceAgentEvent(timeline, { type: 'permission_result', data: { request_id: 'e1', allowed: true, auto: true } })
    const run = lastRunOf(timeline)
    expect(run.permissions).toHaveLength(1)
    expect(run.permissions[0]).toMatchObject({ decision: 'allowed', scope: 'session', auto: true })
    expect(run.pausedMs).toBe(3_000)
    expect(runElapsedMs(run, 6_000)).toBe(3_000)
  })

  it('转录的 escalation scope/auto/reason 映射到同样的展示字段', () => {
    const timeline = timelineFromTranscript([
      { type: 'message', message: { role: 'user', content: '写两个文件' } },
      { type: 'escalation', escalation_id: 'e1', tool_name: 'write', granted: true, scope: 'session' },
      { type: 'escalation', escalation_id: 'e2', tool_name: 'write', granted: true, scope: 'session', auto: true },
      { type: 'escalation', escalation_id: 'e3', tool_name: 'write', granted: true, scope: 'session', auto: true, reason: '仅修改目标文件' },
      { type: 'escalation', escalation_id: 'e4', tool_name: 'write', granted: false, scope: 'session', reason: '目标路径在工作区外' },
    ])
    const run = timeline[1]
    if (run.kind !== 'run') throw new Error('expected run')
    expect(run.run.permissions[0]).toMatchObject({ decision: 'allowed', scope: 'session' })
    expect(run.run.permissions[1]).toMatchObject({ decision: 'allowed', scope: 'session', auto: true })
    expect(run.run.permissions[2]).toMatchObject({ decision: 'allowed', auto: true, reason: '仅修改目标文件' })
    expect(run.run.permissions[2]?.scope).toBeUndefined()
    expect(run.run.permissions[3]).toMatchObject({ decision: 'denied', auto: true, reason: '目标路径在工作区外' })
    expect(run.run.permissions[3]?.scope).toBeUndefined()
  })
})

describe('run_error 转录条目', () => {
  it('把当前 run 收束为 error 并带上错误文案', () => {
    const timeline = timelineFromTranscript([
      { type: 'message', timestamp: '1970-01-01T00:00:01.000Z', message: { role: 'user', content: '跑一下' } },
      { type: 'message', timestamp: '1970-01-01T00:00:02.000Z', message: { role: 'assistant', content: '开始' } },
      { type: 'run_error', timestamp: '1970-01-01T00:00:05.000Z', message: '上游 500' },
    ])
    const run = timeline[1]
    if (run.kind !== 'run') throw new Error('expected run')
    expect(run.run.status).toBe('error')
    expect(run.run.errorMessage).toBe('上游 500')
  })

  it('这一轮还没写入任何内容时补一个空 run 承载错误', () => {
    const timeline = timelineFromTranscript([
      { type: 'message', timestamp: '1970-01-01T00:00:01.000Z', message: { role: 'user', content: '跑一下' } },
      { type: 'run_error', timestamp: '1970-01-01T00:00:03.000Z', message: '模型不可用' },
    ])
    const run = timeline[1]
    if (run.kind !== 'run') throw new Error('expected run')
    expect(run.run.status).toBe('error')
    expect(run.run.errorMessage).toBe('模型不可用')
    expect(run.run.steps).toHaveLength(0)
  })

  it('实时 error 在 reconcile 后不会被转录的完成状态覆盖', () => {
    vi.setSystemTime(0)
    let current = reduceAll([{ type: 'agent_start', data: {} }], appendUserMessage([], '问题', 'message-1', 0))
    vi.setSystemTime(2_000)
    current = reduceAgentEvent(current, { type: 'agent_error', data: { message: '上游中断' } })
    // 旧服务端的转录没有 run_error：对应 run 是正常完成
    const transcript = timelineFromTranscript([
      { type: 'message', timestamp: '1970-01-01T00:00:00.000Z', message_id: 'message-1', message: { role: 'user', content: '问题' } },
      { type: 'message', timestamp: '1970-01-01T00:00:01.000Z', message: { role: 'assistant', content: '回答' } },
    ])
    const reconciled = reconcileTimeline(current, transcript)
    const run = reconciled[1]
    if (run.kind !== 'run') throw new Error('expected run')
    expect(run.run.status).toBe('error')
    expect(run.run.errorMessage).toBe('上游中断')
    expect(run.run.elapsedMs).toBe(2_000)
  })
})

describe('run_changes(后端清单差)', () => {
  const changesPayload = {
    turn_id: 'turn-1',
    run_ids: ['run-1'],
    total: 1,
    files: [{ path: 'images/out.png', kind: 'added' as const, size: 2048, additions: 0, deletions: 0, has_diff: true }],
  }

  it('终态之后到达的 run_changes 挂到最后一个 run:不新开 run、不改状态', () => {
    const timeline = reduceAll([
      { type: 'text_delta', data: { delta: '回复' } },
      { type: 'agent_done', data: {} },
      { type: 'run_changes', data: changesPayload },
    ])
    expect(timeline).toHaveLength(1)
    const item = timeline[0]
    if (item.kind !== 'run') throw new Error('expected run')
    expect(item.run.status).toBe('done')
    expect(item.run.changes).toMatchObject({ turnId: 'turn-1', total: 1, incomplete: false })
    expect(item.run.changes?.files[0]?.path).toBe('images/out.png')
  })

  it('挂在已取消/出错的 run 上也生效,后到的 run_changes 替换旧值', () => {
    const timeline = reduceAll([
      { type: 'agent_start', data: {} },
      { type: 'agent_error', data: { message: '出错' } },
      { type: 'run_changes', data: changesPayload },
      { type: 'run_changes', data: { ...changesPayload, turn_id: 'turn-2' } },
    ])
    const item = timeline[0]
    if (item.kind !== 'run') throw new Error('expected run')
    expect(item.run.status).toBe('error')
    expect(item.run.changes?.turnId).toBe('turn-2')
  })

  it('时间线里没有任何 run 时忽略', () => {
    expect(reduceAll([{ type: 'run_changes', data: changesPayload }])).toEqual([])
  })

  it('total 小于 files.length 时以 files.length 为准,incomplete 透传', () => {
    const timeline = reduceAll([
      { type: 'agent_start', data: {} },
      { type: 'agent_done', data: {} },
      { type: 'run_changes', data: { ...changesPayload, total: 0, incomplete: true } },
    ])
    const item = timeline[0]
    if (item.kind !== 'run') throw new Error('expected run')
    expect(item.run.changes?.total).toBe(1)
    expect(item.run.changes?.incomplete).toBe(true)
  })

  it('timelineFromTranscript 把 run_changes 条目挂到当前最后一个 run', () => {
    const timeline = timelineFromTranscript([
      { type: 'message', message_id: 'message-1', timestamp: '1970-01-01T00:00:00.000Z', message: { role: 'user', content: '第一问' } },
      { type: 'message', timestamp: '1970-01-01T00:00:02.000Z', message: { role: 'assistant', content: '第一答' } },
      { type: 'run_changes', timestamp: '1970-01-01T00:00:02.500Z', ...changesPayload },
      { type: 'message', message_id: 'message-2', timestamp: '1970-01-01T00:01:00.000Z', message: { role: 'user', content: '第二问' } },
      { type: 'message', timestamp: '1970-01-01T00:01:02.000Z', message: { role: 'assistant', content: '第二答' } },
    ])
    expect(timeline).toHaveLength(4)
    const first = timeline[1]
    const second = timeline[3]
    if (first.kind !== 'run' || second.kind !== 'run') throw new Error('expected runs')
    expect(first.run.changes?.turnId).toBe('turn-1')
    expect(second.run.changes).toBeUndefined()
  })

  it('reconcileTimeline 保留实时收到的 changes(转录尚未写入)', () => {
    vi.setSystemTime(0)
    let current = reduceAll([{ type: 'agent_start', data: {} }], appendUserMessage([], '问题', 'message-1', 0))
    vi.setSystemTime(2_000)
    current = reduceAll([
      { type: 'agent_done', data: {} },
      { type: 'run_changes', data: changesPayload },
    ], current)
    // 终态瞬间拉到的转录还没写入 run_changes 条目
    const transcript = timelineFromTranscript([
      { type: 'message', timestamp: '1970-01-01T00:00:00.000Z', message_id: 'message-1', message: { role: 'user', content: '问题' } },
      { type: 'message', timestamp: '1970-01-01T00:00:02.000Z', message: { role: 'assistant', content: '回答' } },
    ])
    const reconciled = reconcileTimeline(current, transcript)
    const run = reconciled[1]
    if (run.kind !== 'run') throw new Error('expected run')
    expect(run.run.changes?.turnId).toBe('turn-1')
  })
})
