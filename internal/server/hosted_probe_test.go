package server

import (
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func useHostedProbePolicy(t *testing.T, policy HostedProbePolicy) {
	t.Helper()
	SetHostedProbePolicy(policy)
	t.Cleanup(func() { SetHostedProbePolicy(HostedProbePolicy{}) })
}

func probeDelta(delta string) string {
	return `data: {"id":"cm1","choices":[{"index":0,"delta":` + delta + `}]}` + "\n\n"
}

func probeToolDelta(index, name, arguments string) string {
	return probeDelta(`{"tool_calls":[{"index":` + index + `,"id":"call_` + index + `","type":"function",` +
		`"function":{"name":"` + name + `","arguments":` + arguments + `}}]}`)
}

// failAfterReader 先吐出 head，之后任何读取都失败：证明提前结束后没有继续读上游。
type failAfterReader struct {
	head io.Reader
	err  error
}

func (r *failAfterReader) Read(buf []byte) (int, error) {
	n, err := r.head.Read(buf)
	if n > 0 {
		return n, nil
	}
	if err == io.EOF {
		return 0, r.err
	}
	return n, err
}

func probeMessage(t *testing.T, obj map[string]any) map[string]any {
	t.Helper()
	message := firstChoiceMessage(obj)
	if message == nil {
		t.Fatalf("聚合结果缺 choices[0].message: %v", obj)
	}
	return message
}

func TestProbeAggregateZeroPolicyMatchesUpstream(t *testing.T) {
	useHostedProbePolicy(t, HostedProbePolicy{})
	obj, err := probeAggregate(context.Background(), strings.NewReader(webSearchCallStream()))
	if err != nil {
		t.Fatal(err)
	}
	calls := toolCalls(probeMessage(t, obj), webSearchToolName)
	if len(calls) != 1 || calls[0].Query != "玉林 电梯 维保" {
		t.Fatalf("calls = %+v", calls)
	}
}

func TestProbeAggregateKeepsCompleteWebSearchCall(t *testing.T) {
	useHostedProbePolicy(t, HostedProbePolicy{EarlyStop: true, Timeout: time.Minute})
	obj, err := probeAggregate(context.Background(), strings.NewReader(webSearchCallStream()))
	if err != nil {
		t.Fatal(err)
	}
	calls := toolCalls(probeMessage(t, obj), webSearchToolName)
	if len(calls) != 1 || calls[0].ID != "call_1" || calls[0].Query != "玉林 电梯 维保" {
		t.Fatalf("calls = %+v", calls)
	}
}

func TestProbeAggregateStopsOnLongContent(t *testing.T) {
	useHostedProbePolicy(t, HostedProbePolicy{EarlyStop: true})
	stream := probeDelta(`{"role":"assistant","content":"`+strings.Repeat("写", 200)+`"}`) +
		probeDelta(`{"content":"`+strings.Repeat("字", 200)+`"}`)
	body := &failAfterReader{head: strings.NewReader(stream), err: errors.New("不应继续读取上游")}
	obj, err := probeAggregate(context.Background(), body)
	if err != nil {
		t.Fatalf("长正文应提前结束，却继续读取: %v", err)
	}
	message := probeMessage(t, obj)
	if len(anySlice(message["tool_calls"])) != 0 || asString(message["content"]) != "" {
		t.Fatalf("提前结束应返回空消息: %v", message)
	}
}

func TestProbeAggregateShortPreambleStillSearches(t *testing.T) {
	useHostedProbePolicy(t, HostedProbePolicy{EarlyStop: true})
	stream := probeDelta(`{"role":"assistant","content":"我先查一下最新规定。"}`) +
		probeToolDelta("0", webSearchToolName, `"{\"query\":\"电梯 维保 新规\"}"`) +
		"data: [DONE]\n\n"
	obj, err := probeAggregate(context.Background(), strings.NewReader(stream))
	if err != nil {
		t.Fatal(err)
	}
	calls := toolCalls(probeMessage(t, obj), webSearchToolName)
	if len(calls) != 1 || calls[0].Query != "电梯 维保 新规" {
		t.Fatalf("calls = %+v", calls)
	}
}

func TestProbeAggregateStopsOnOtherToolCall(t *testing.T) {
	useHostedProbePolicy(t, HostedProbePolicy{EarlyStop: true})
	stream := probeToolDelta("0", "apply_patch", `"{\"input\":\"*** Begin Patch"`)
	body := &failAfterReader{head: strings.NewReader(stream), err: errors.New("不应继续读取上游")}
	obj, err := probeAggregate(context.Background(), body)
	if err != nil {
		t.Fatalf("调用其它工具应提前结束: %v", err)
	}
	if calls := anySlice(probeMessage(t, obj)["tool_calls"]); len(calls) != 0 {
		t.Fatalf("不应带出工具调用: %v", calls)
	}
}

func TestProbeAggregateKeepsHostedCallBeforeOtherTool(t *testing.T) {
	useHostedProbePolicy(t, HostedProbePolicy{EarlyStop: true})
	stream := probeToolDelta("0", webSearchToolName, `"{\"query\":\"go 1.26 release\"}"`) +
		probeToolDelta("1", "shell", `"{\"command\":\"ls"`)
	body := &failAfterReader{head: strings.NewReader(stream), err: errors.New("不应继续读取上游")}
	obj, err := probeAggregate(context.Background(), body)
	if err != nil {
		t.Fatal(err)
	}
	message := probeMessage(t, obj)
	calls := anySlice(message["tool_calls"])
	if len(calls) != 1 {
		t.Fatalf("只应保留托管工具调用: %v", calls)
	}
	hosted := toolCalls(message, webSearchToolName)
	if len(hosted) != 1 || hosted[0].Query != "go 1.26 release" {
		t.Fatalf("hosted = %+v", hosted)
	}
}

func TestProbeAggregateTimeoutDegradesToNoCall(t *testing.T) {
	useHostedProbePolicy(t, HostedProbePolicy{Timeout: 10 * time.Millisecond})
	ctx, cancel := hostedProbeGuard(context.Background())
	defer cancel()
	reader, writer := io.Pipe()
	defer writer.Close()
	go func() {
		<-ctx.Done()
		_ = reader.CloseWithError(ctx.Err())
	}()
	obj, err := probeAggregate(ctx, reader)
	if err != nil {
		t.Fatalf("超时应降级为不调用: %v", err)
	}
	if calls := anySlice(probeMessage(t, obj)["tool_calls"]); len(calls) != 0 {
		t.Fatalf("超时不应带出工具调用: %v", calls)
	}
}

func TestProbeAggregateStreamErrorStillFails(t *testing.T) {
	useHostedProbePolicy(t, HostedProbePolicy{EarlyStop: true, Timeout: time.Minute})
	broken := errors.New("connection reset")
	body := &failAfterReader{head: strings.NewReader(probeDelta(`{"role":"assistant"}`)), err: broken}
	if _, err := probeAggregate(context.Background(), body); !errors.Is(err, broken) {
		t.Fatalf("err = %v, want %v", err, broken)
	}
}

func TestTuneHostedProbeOverridesEffort(t *testing.T) {
	useHostedProbePolicy(t, HostedProbePolicy{Effort: "low"})
	probe := map[string]any{"reasoning_effort": "high"}
	tuneHostedProbe(probe)
	if probe["reasoning_effort"] != "low" {
		t.Fatalf("reasoning_effort = %v", probe["reasoning_effort"])
	}

	SetHostedProbePolicy(HostedProbePolicy{})
	probe = map[string]any{"reasoning_effort": "high"}
	tuneHostedProbe(probe)
	if probe["reasoning_effort"] != "high" {
		t.Fatalf("零值策略不应改档位: %v", probe["reasoning_effort"])
	}
}

func TestHostedProbeGuardWithoutTimeoutKeepsContext(t *testing.T) {
	useHostedProbePolicy(t, HostedProbePolicy{})
	ctx, cancel := hostedProbeGuard(context.Background())
	defer cancel()
	if _, hasDeadline := ctx.Deadline(); hasDeadline {
		t.Fatal("未配置超时不应加 deadline")
	}
}

func TestWebSearchDisabledSkipsProbe(t *testing.T) {
	useHostedProbePolicy(t, HostedProbePolicy{WebSearchDisabled: true})
	fake := &searchToolFake{}
	handler := newSearchToolHandler(fake)
	// 关闭后不再有探测轮：第一次 chat 就是最终答案。
	fake.chatCalls = 1
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest("POST", "/v1/messages", strings.NewReader(
		messagesBodyWithTools(`{"type":"web_search_20250305","name":"web_search"}`))))

	if rec.Code != 200 {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	if fake.chatCalls != 2 || len(fake.searchQ) != 0 {
		t.Fatalf("关闭托管 web_search 后应只有 1 次 chat、0 次检索：chat=%d search=%v", fake.chatCalls-1, fake.searchQ)
	}
	var final map[string]any
	_ = decodeJSON(fake.chatBodies[0], &final)
	if bodyHasTool(final, "web_search") {
		t.Fatalf("最终调用不应带 web_search 声明: %v", final["tools"])
	}
}
