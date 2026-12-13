package upstream

import (
	"os"
	"strings"
	"testing"
)

// 真实泄漏样本：2026-12-13 从用户 DSH 会话 session-1a853e7d 的存档里取出，
// 是网关原样转给客户端的 text block（上游 reasoning_content 只吐了 1 个
// token，整段英文 CoT 被塞进 content，末尾跟一个 </think> 再接中文正文）。
//
// 上一版只摘 </think> 标签，CoT 本体照样留在正文里——用户在界面上看到大段
// 英文思考。这一版把标签前那段英文整体转到 thinking 通道。
//
// 样本里 idx28 最长（16K 字符 CoT + 一句中文正文），idx46/52 是纯 CoT
// （模型思考中调工具，本来就没有正文），idx53 是短 CoT + 中文正文。
func TestThinkTagRealCoTTailMovesToThinking(t *testing.T) {
	cases := []struct {
		file      string
		wantBody  string // 正文必须是这段中文，且必须以它开头
		bodyEmpty bool
	}{
		{"testdata/real_cot_leak_28.txt", "顶栏和程序坞在两张截图里都看不见", false},
		{"testdata/real_cot_leak_53.txt", "顶栏还有个**分翼模式**", false},
		{"testdata/real_cot_leak_46.txt", "", true},
		{"testdata/real_cot_leak_52.txt", "", true},
	}
	for _, c := range cases {
		raw, err := os.ReadFile(c.file)
		if err != nil {
			t.Skipf("缺少样本 %s", c.file)
		}
		full := string(raw)
		// 按 5 字节切，覆盖标签跨分片。
		var tt ThinkTag
		var think, body strings.Builder
		for i := 0; i < len(full); i += 5 {
			e := min(i+5, len(full))
			a, b := tt.Feed(full[i:e])
			think.WriteString(a)
			body.WriteString(b)
		}
		a, b := tt.Flush()
		think.WriteString(a)
		body.WriteString(b)
		got, th := body.String(), think.String()

		for _, bad := range []string{"</think", "<think"} {
			if strings.Contains(got, bad) {
				t.Fatalf("%s 正文仍含标签 %q", c.file, bad)
			}
		}
		if c.bodyEmpty {
			if got != "" {
				t.Fatalf("%s 应该没有正文，实际 %q", c.file, first(got, 120))
			}
			if th == "" {
				t.Fatalf("%s 思考通道不该为空", c.file)
			}
			continue
		}
		if !strings.HasPrefix(got, c.wantBody) {
			t.Fatalf("%s 正文应从中文字句开始，实际 %q", c.file, first(got, 160))
		}
		if strings.Contains(got, "Confirmed") || strings.Contains(got, "Hmm —") {
			t.Fatalf("%s 英文 CoT 仍在正文: %q", c.file, first(got, 160))
		}
		if !strings.Contains(th, "Confirmed") && !strings.Contains(th, "Important") &&
			!strings.Contains(th, "Hmm") {
			t.Fatalf("%s 英文 CoT 没进思考通道: %q", c.file, first(th, 120))
		}
	}
}

// 中文正文开头不能被压住：首片只要见到汉字就走快路径，立即返回。
func TestThinkTagChineseHeadNotBuffered(t *testing.T) {
	var tt ThinkTag
	think, body := tt.Feed("我先查看一下这个目录的实际状态")
	if think != "" || body != "我先查看一下这个目录的实际状态" {
		t.Fatalf("中文首片被扣住: think=%q body=%q", think, body)
	}
}

// 英文正文（没有 </think>）最终必须原样吐出，不能被吞掉。
func TestThinkTagEnglishBodyFlushedWhenNoTag(t *testing.T) {
	const s = "The answer is straightforward: the resolver walks the layer stack in order."
	var tt ThinkTag
	var think, body strings.Builder
	for i := 0; i < len(s); i += 9 {
		a, b := tt.Feed(s[i:min(i+9, len(s))])
		think.WriteString(a)
		body.WriteString(b)
	}
	a, b := tt.Flush()
	think.WriteString(a)
	body.WriteString(b)
	if think.String() != "" {
		t.Fatalf("不该有思考: %q", think.String())
	}
	if body.String() != s {
		t.Fatalf("英文正文丢了: %q", body.String())
	}
}

func first(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
