// hosted_probe.go 托管工具探测轮的保护策略（fork 扩展，独立于 searchtool.go）。
//
// 探测轮在向客户端写出任何字节之前同步执行；模型一次性输出长正文或大段工具参数时，
// 整轮聚合可能超过反向代理的首包超时（Cloudflare 524）。这里提供四个可热更新的开关：
// 关闭托管 web_search、探测超时、探测档位、探测提前结束。零值等同上游原版行为。
package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/misakano7545/workbuddy2api-panel/internal/upstream"
)

// HostedProbePolicy 托管工具探测策略。零值 = 上游原版行为。
type HostedProbePolicy struct {
	WebSearchDisabled bool
	Timeout           time.Duration
	Effort            string
	EarlyStop         bool
}

// hostedProbeContentBudget 模型在调用托管工具前允许输出的正文字符数；超过即判定本轮不调用。
const hostedProbeContentBudget = 300

var hostedProbePolicy atomic.Pointer[HostedProbePolicy]

// SetHostedProbePolicy 热替换托管工具探测策略。
func SetHostedProbePolicy(policy HostedProbePolicy) {
	hostedProbePolicy.Store(&policy)
}

func loadHostedProbePolicy() HostedProbePolicy {
	if policy := hostedProbePolicy.Load(); policy != nil {
		return *policy
	}
	return HostedProbePolicy{}
}

func hostedWebSearchOff() bool {
	return loadHostedProbePolicy().WebSearchDisabled
}

func hostedProbeGuard(ctx context.Context) (context.Context, context.CancelFunc) {
	timeout := loadHostedProbePolicy().Timeout
	if timeout <= 0 {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, timeout)
}

func tuneHostedProbe(probe map[string]any) {
	if effort := loadHostedProbePolicy().Effort; effort != "" {
		probe["reasoning_effort"] = effort
	}
}

type hostedProbeVerdict int

const (
	hostedProbeContinue hostedProbeVerdict = iota
	hostedProbeSkip
	hostedProbeKeep
)

type hostedProbePart struct {
	Content   any `json:"content"`
	ToolCalls []struct {
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	} `json:"tool_calls"`
}

type hostedProbeWatch struct {
	contentRunes int
	sawHosted    bool
}

func (w *hostedProbeWatch) feed(line string) hostedProbeVerdict {
	payload, ok := strings.CutPrefix(strings.TrimRight(line, "\r\n"), "data: ")
	if !ok || payload == "[DONE]" {
		return hostedProbeContinue
	}
	var frame struct {
		Choices []struct {
			Delta   hostedProbePart `json:"delta"`
			Message hostedProbePart `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal([]byte(payload), &frame) != nil {
		return hostedProbeContinue
	}
	for _, choice := range frame.Choices {
		for _, part := range []hostedProbePart{choice.Delta, choice.Message} {
			if text, isText := part.Content.(string); isText {
				w.contentRunes += utf8.RuneCountInString(text)
			}
			for _, call := range part.ToolCalls {
				name := call.Function.Name
				switch {
				case name == "":
				case name == webSearchToolName || name == imageToolName:
					w.sawHosted = true
				case w.sawHosted:
					return hostedProbeKeep
				default:
					return hostedProbeSkip
				}
			}
		}
	}
	if !w.sawHosted && w.contentRunes > hostedProbeContentBudget {
		return hostedProbeSkip
	}
	return hostedProbeContinue
}

func hostedProbeNoCall() map[string]any {
	return map[string]any{"choices": []any{map[string]any{
		"message": map[string]any{"role": "assistant", "content": ""},
	}}}
}

// hostedProbeHostedOnly 提前结束时只保留托管工具调用：后面那个被截断的调用没有对应的工具结果，
// 留在探测上下文里会让下一轮探测带着悬空的 tool_call。
func hostedProbeHostedOnly(obj map[string]any, err error) (map[string]any, error) {
	if err != nil {
		return obj, err
	}
	message := firstChoiceMessage(obj)
	if message == nil {
		return obj, nil
	}
	kept := make([]any, 0, 1)
	for _, call := range anySlice(message["tool_calls"]) {
		entry, _ := call.(map[string]any)
		function, _ := entry["function"].(map[string]any)
		if name := asString(function["name"]); name == webSearchToolName || name == imageToolName {
			kept = append(kept, entry)
		}
	}
	if len(kept) == 0 {
		delete(message, "tool_calls")
	} else {
		message["tool_calls"] = kept
	}
	return obj, nil
}

// probeAggregate 聚合探测流。策略为零值时直接走 upstream.Aggregate；否则边读边判：
// 模型已开始输出正文或调用其它工具 → 提前结束并按「本轮不调用托管工具」返回；
// 探测超时 → 同样按不调用返回，由调用方继续普通对话。
func probeAggregate(ctx context.Context, body io.Reader) (map[string]any, error) {
	policy := loadHostedProbePolicy()
	if !policy.EarlyStop && policy.Timeout <= 0 {
		return upstream.Aggregate(body)
	}
	start := time.Now()
	var raw bytes.Buffer
	reader := bufio.NewReaderSize(io.TeeReader(body, &raw), 64*1024)
	watch := hostedProbeWatch{}
	for {
		line, err := reader.ReadString('\n')
		if policy.EarlyStop {
			switch watch.feed(line) {
			case hostedProbeSkip:
				log.Printf("[probe] 托管工具探测提前结束：模型本轮不调用托管工具（%s）", time.Since(start).Round(time.Millisecond))
				return hostedProbeNoCall(), nil
			case hostedProbeKeep:
				return hostedProbeHostedOnly(upstream.Aggregate(&raw))
			}
		}
		if err == io.EOF || strings.HasPrefix(line, "data: [DONE]") {
			break
		}
		if err != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				log.Printf("WARN: [probe] 托管工具探测超过 %s，降级为普通对话", policy.Timeout)
				return hostedProbeNoCall(), nil
			}
			return nil, err
		}
	}
	return upstream.Aggregate(&raw)
}
