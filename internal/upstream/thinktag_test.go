package upstream

import "testing"

func TestThinkTagSplit(t *testing.T) {
	think, body := SplitThinkTags("<think:6124c78e>先看代码</think:6124c78e>答案是 42")
	if think != "先看代码" || body != "答案是 42" {
		t.Fatalf("think=%q body=%q", think, body)
	}
}

// 标签被切在任意位置（流式分片）都要拼回同一结果。
func TestThinkTagSplitAcrossChunks(t *testing.T) {
	full := "<think:ab12>CoT</think:ab12>Answer"
	if think, body := SplitThinkTags(full); think != "CoT" || body != "Answer" {
		t.Fatalf("一次性: think=%q body=%q", think, body)
	}
	for cut := 1; cut < len(full); cut++ {
		var tt ThinkTag
		var think, body string
		for _, s := range []string{full[:cut], full[cut:]} {
			a, b := tt.Feed(s)
			think += a
			body += b
		}
		a, b := tt.Flush()
		think += a
		body += b
		if think != "CoT" || body != "Answer" {
			t.Fatalf("cut=%d think=%q body=%q", cut, think, body)
		}
	}
}

// 正文里聊控制 token 时，反引号包裹的示例不能被改写（这是模型写文档的常态）。
// 不带反引号、直接裸写 "<think:abc>" 的，与真标签无法区分，按标签处理。
func TestThinkTagDisabledWhenNotAtStart(t *testing.T) {
	const s = "文档里写 `<think:abc>` 是控制 token"
	if think, body := SplitThinkTags(s); think != "" || body != s {
		t.Fatalf("think=%q body=%q", think, body)
	}
}

// 没命中时首片就要原样吐出（不能为了判断开头而扣住正文）。
func TestThinkTagFastPathEmitsImmediately(t *testing.T) {
	var tt ThinkTag
	if think, body := tt.Feed("你好"); think != "" || body != "你好" {
		t.Fatalf("首片未即时吐出: think=%q body=%q", think, body)
	}
}

// 裸 <think> / </think>（不带冒号后缀）也要摘出来。
func TestThinkTagSplitBareTag(t *testing.T) {
	think, body := SplitThinkTags("<think>先看代码</think>答案是 42")
	if think != "先看代码" || body != "答案是 42" {
		t.Fatalf("裸标签: think=%q body=%q", think, body)
	}
}

// 裸标签跨分片也要拼回同一结果。
func TestThinkTagSplitBareTagAcrossChunks(t *testing.T) {
	full := "<think>CoT</think>Answer"
	if think, body := SplitThinkTags(full); think != "CoT" || body != "Answer" {
		t.Fatalf("一次性: think=%q body=%q", think, body)
	}
	for cut := 1; cut < len(full); cut++ {
		var tt ThinkTag
		var think, body string
		for _, s := range []string{full[:cut], full[cut:]} {
			a, b := tt.Feed(s)
			think += a
			body += b
		}
		a, b := tt.Flush()
		think += a
		body += b
		if think != "CoT" || body != "Answer" {
			t.Fatalf("裸标签 cut=%d think=%q body=%q", cut, think, body)
		}
	}
}

// "<thinking" 这种正文里出现的单词前缀不是标签，不该被改写。
func TestThinkTagDoesNotSplitThinkingWord(t *testing.T) {
	const s = "<thinking>是英文单词"
	if think, body := SplitThinkTags(s); think != "" || body != s {
		t.Fatalf("think=%q body=%q", think, body)
	}
}

// 真实破损形态（2026-12-12 实测 wb2api 上游）：整段 CoT 已走
// reasoning_content，但尾巴被拼进正文开头、前面没有开标签，只有裸 </think>
// 收尾。此时 </think> 必须摘掉，两侧正文都要保留。
func TestThinkTagStripsOrphanCloseTag(t *testing.T) {
	const s = "list at the end. Not too long.</think>我这边没法直接读仓库文件"
	think, body := SplitThinkTags(s)
	if think != "" {
		t.Fatalf("不该进思考通道: think=%q", think)
	}
	if want := "list at the end. Not too long.我这边没法直接读仓库文件"; body != want {
		t.Fatalf("body=%q want=%q", body, want)
	}
}

// 反引号里的示例标签不是标签，一段都不能改。
func TestThinkTagKeepsBacktickedExamples(t *testing.T) {
	const s = "正文里这类 ` think ` 解析器最常见的坑，还有 `</think` 和 ` Think `"
	if think, body := SplitThinkTags(s); think != "" || body != s {
		t.Fatalf("think=%q body=%q", think, body)
	}
}

// 正常请求（思考在 reasoning_content、正文干净）走 </think> 之外的路径时不能误伤。
func TestThinkTagPlainTextUntouched(t *testing.T) {
	const s = "熵是衡量系统混乱程度的物理量。the thinking process is fine."
	if think, body := SplitThinkTags(s); think != "" || body != s {
		t.Fatalf("think=%q body=%q", think, body)
	}
}

// 关闭标签后的中文紧贴（真实上游形态）也要能识别。
func TestThinkTagCloseTagTouchingCJK(t *testing.T) {
	const s = "考虑完了</think>答案就在这里"
	if think, body := SplitThinkTags(s); think != "" || body != "考虑完了答案就在这里" {
		t.Fatalf("think=%q body=%q", think, body)
	}
}

// 跨分片：</think> 被劈成 "</th" + "ink>" 两片也要摘掉。
func TestThinkTagOrphanCloseAcrossChunks(t *testing.T) {
	full := "思考尾巴</think>正文开始"
	want := "思考尾巴正文开始"
	for cut := 1; cut < len(full); cut++ {
		var tt ThinkTag
		var think, body string
		for _, s := range []string{full[:cut], full[cut:]} {
			a, b := tt.Feed(s)
			think += a
			body += b
		}
		a, b := tt.Flush()
		think += a
		body += b
		if think != "" || body != want {
			t.Fatalf("cut=%d think=%q body=%q want=%q", cut, think, body, want)
		}
	}
}
