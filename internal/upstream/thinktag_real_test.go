package upstream

import (
	"os"
	"strings"
	"testing"
)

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

	// 1) 分隔用的 </think> 必须消失。
	if strings.Contains(got, "Not too long.</think>") {
		t.Fatalf("分隔符未被摘除")
	}
	// 2) 两侧内容都在。
	if !strings.Contains(got, "Not too long.") || !strings.Contains(got, "我这边没法直接读仓库文件") {
		t.Fatalf("正文丢了内容")
	}
	// 3) 反引号里的示例标签原样保留（模型在讲解析器时确实这么写）。
	for _, want := range []string{"`<thi`", "`</think>`"} {
		if !strings.Contains(got, want) {
			t.Fatalf("示例文本被误摘: %q", want)
		}
	}
	// 4) 正文不该被塞进思考通道。
	if think.Len() != 0 {
		t.Fatalf("思考通道不该有内容: %.120q", think.String())
	}
}
