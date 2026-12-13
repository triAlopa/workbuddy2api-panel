package upstream

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// backtickInline 匹配行内反引号包裹的片段。
var backtickInline = regexp.MustCompile("`[^`]*`")

// 真实破损样本（2026-12-12 从 wb2api 上游抓的 cn:deepseek-v4.1-flash 流式
// 响应，正文段）：整段 CoT 已走 reasoning_content，尾巴 "…Not too long." 被
// 拼进正文开头，中间夹一个孤立的 </think>，后面直接接真正的正文。
//
// 修复目标：这个 </think> 不能出现在正文里；两侧内容都要保留；正文里举例
// 提到的 `` ` think ` `` / `` `</think` `` 不能被误摘。
func TestThinkTagRealUpstreamLeak(t *testing.T) {
	raw, err := os.ReadFile("testdata/real_leak_body.txt")
	if err != nil {
		t.Skip("无真实样本")
	}
	s := string(raw)
	if !strings.Contains(s, "</think>") {
		t.Skip("样本已不含漏出标签")
	}
	// 按 7 字节切，覆盖标签跨分片。
	var tt ThinkTag
	var think, body strings.Builder
	for i := 0; i < len(s); i += 7 {
		e := min(i+7, len(s))
		a, b := tt.Feed(s[i:e])
		think.WriteString(a)
		body.WriteString(b)
	}
	a, b := tt.Flush()
	think.WriteString(a)
	body.WriteString(b)
	got := body.String()

	// 1) 分隔用的 </think> 必须消失。反引号里的是模型举例的示例文本，
	//    先剔掉再检查，否则 `</think` 这种会误报。
	stripped := backtickInline.ReplaceAllString(got, "")
	if strings.Contains(stripped, "</think") || strings.Contains(stripped, "<think") {
		t.Fatalf("正文仍含裸标签")
	}
	// 2) 标签前那段英文是 CoT 尾巴，必须整体移到思考通道，不能留在正文。
	if !strings.HasPrefix(got, "我这边没法直接读仓库文件") {
		t.Fatalf("正文应从中文字句开始，实际 %.160q", got)
	}
	if strings.Contains(got, "Not too long.") {
		t.Fatalf("CoT 尾巴仍留在正文: %.160q", got)
	}
	if !strings.Contains(think.String(), "Not too long.") {
		t.Fatalf("CoT 尾巴没进思考通道: %.120q", think.String())
	}
	// 3) 反引号里的示例标签原样保留（模型在讲解析器时确实这么写）。
	for _, want := range []string{"`<thi`", "`</think>`"} {
		if !strings.Contains(got, want) {
			t.Fatalf("示例文本被误摘: %q", want)
		}
	}
}
