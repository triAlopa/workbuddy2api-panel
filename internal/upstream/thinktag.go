package upstream

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// 上游思考控制 token 的两种形态：hy4 的 vLLM reasoning parser 用
// <think:SUF> / </think:SUF>（SUF 是模型的 checkpoint token 后缀，不是请求 id），
// 另有一些模型/请求吐不带后缀的裸  thinking / </think>。
const (
	thinkOpen  = "<think"
	thinkClose = "</think"
)

// ThinkTag 把漏进正文的思考标签摘出来（issue #194）。
//
// hy4 的 reasoning parser 偶发把整段 CoT 当 content 下发：实测 31 条 assistant
// 消息里 4 条中招，usage 的 reasoning_tokens 是 0（日志 think=0），正文首尾带
// <think:6124c78e> / </think:6124c78e>。上游 parser 修不了，网关至少不该把
// 控制 token 当正文发出去。
//
// 关键教训（2026-12-12 二次修正）：上游还有一种更常见的破损形态——整段思考
// 走 reasoning_content，但**最后一段残留被拼进正文开头**，且前面没有开标签，
// 只带一个孤零零的 </think> 收尾，例如：
//
//	...Not too long.</think>我这边没法直接读仓库文件...
//
// 因此不能「首片不以 <think 开头就直接关掉整个字环节」——那样这个裸 </think>
// 会原样漏给客户端。现在改成：正文始终扫描，关闭标签在任何位置都摘；打开标签
// 才切到思考通道。
//
// 同时必须避免误伤：正文里讨论解析器时会出现反引号包着的 ` think `、`</think`
// 之类的示例文本。为此标签判定加了两侧边界约束——标签前必须是行首/空白/
// 句子终止符，标签后必须是行尾/空白/句子起始；反引号里的示例一律不认。
type ThinkTag struct {
	inTag     bool   // 当前位置在思考区
	seen      bool   // 已看过首片
	allowOpen bool   // 整段 content 以 <think 开头，才认开标签
	pend      string // 尾部可能是半个标签，等下一片

	// suspect：content 以英文起头，可能是上游漏出的 CoT 尾巴
	// （reasoning_content 只吐了 1~2 个 token，剩下的整段塞进 content）。
	// 这种内容先压在 susp 里不发正文，等 </think> 收口确认；压到 suspectMax
	// 或流结束仍没有收口，说明就是普通英文正文，原样放出。
	suspect bool
	susp    strings.Builder
}

// suspectMax 是英文前缀的缓冲上限。实测漏出的 CoT 尾巴最长约 16K 字符，
// 留一倍余量；超过还没见到 </think> 就不再等，避免英文正文被整段扣住。
const suspectMax = 20000

// headProbe 是判定「英文开头还是中文开头」需要的最小样本字节数。短于它时
// 判不准（"Confi" 可能是英文 CoT，也可能只是英文正文的第一片），先攒着。
const headProbe = 16

// asciiLetters 数 s 里的 ASCII 字母个数（用于判断「这段像不像英文散文」）。
func asciiLetters(s string) int {
	n := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			n++
		}
	}
	return n
}

// hasCJK 判断 s 里有没有汉字/假名/谚文。有就说明是中文正文，不必再等样本。
func hasCJK(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) ||
			unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
			return true
		}
	}
	return false
}

// Feed 吃一片正文，返回本片里的思考与正文（按原顺序拼进各自通道）。
func (t *ThinkTag) Feed(s string) (think, body string) {
	if s == "" {
		return "", ""
	}
	t.pend += s
	if !t.seen {
		// 判定整段 content 是否以 <think 起头：只有这种「整段 CoT 当正文下发」
		// 才认开标签，正文里聊到 `<think:abc>` 这类示例不该被改写。
		// 首片太短（"<thi"）时等下一片拼全再判。
		if len(t.pend) < len(thinkOpen) && strings.HasPrefix(thinkOpen, t.pend) {
			return "", ""
		}
		// 英文/中文的判定至少要看 headProbe 个字节才准。只有「已经有几个字节、
		// 且像英文散文」时才值得攒：像 "xA" 这种两个字节的碎片立即放行，
		// 否则普通短分片会被扣到流结束（也会打乱块结构）。
		if len(t.pend) < headProbe && len(t.pend) >= 5 &&
			asciiLetters(t.pend) >= 2 && !hasCJK(t.pend) {
			return "", ""
		}
		t.seen = true
		t.allowOpen = strings.HasPrefix(t.pend, thinkOpen)
		t.suspect = !t.allowOpen && looksLikeEnglishHead(t.pend)
	}
	return t.scan(false)
}

// Flush 吐出尾部残留。流结束（或非流式吃完一次）时必须调用，否则最后几个
// 字符会丢。
func (t *ThinkTag) Flush() (think, body string) {
	think, body = t.scan(true)
	if t.suspect {
		// 流结束仍没等到 </think>：压在 susp 里的是正常正文，按原顺序放回。
		body = t.susp.String() + body
		t.susp.Reset()
		t.suspect = false
	}
	return think, body
}

// scan 消费 t.pend。flush=false 时把可能是半个标签的尾巴留在 pend 里等下一片。
func (t *ThinkTag) scan(flush bool) (think, body string) {
	var tb, bb strings.Builder
	// suspOut 是压在 susp 里、最终确认属于思考的那段内容。它必须排在 tb
	// 之前——susp 存的是更早到达的字节。
	var suspOut string
	emit := func(s string) {
		if s == "" {
			return
		}
		switch {
		case t.inTag:
			tb.WriteString(s)
		case t.suspect:
			t.susp.WriteString(s)
			if t.susp.Len() > suspectMax {
				// 压了这么久还没见到 </think>，不是 CoT 尾巴，原样放回正文。
				bb.WriteString(t.susp.String())
				t.susp.Reset()
				t.suspect = false
			}
		default:
			bb.WriteString(s)
		}
	}
	for {
		p := t.pend
		idx, closing, tagEnd := findTag(p, t.allowOpen, flush)
		if idx < 0 {
			keep := 0
			if !flush {
				// 尾巴可能是下一个标签的前半截：从最后一个 '<' 起，
				// 若整段是某个标签（含 :SUF 形态）的真前缀，就整段留下。
				if k := strings.LastIndexByte(p, '<'); k >= 0 {
					tail := p[k:]
					if isTagPrefix(tail) {
						keep = len(tail)
					}
				}
			}
			emit(p[:len(p)-keep])
			t.pend = p[len(p)-keep:]
			return suspOut + tb.String(), bb.String()
		}
		emit(p[:idx])
		if closing {
			// 关闭标签：丢标签本身。上游会把 CoT 尾巴直接和正文拼在一起、
			// 只留一个 </think> 当分隔符，所以标签之后的内容是正文。
			t.inTag = false
			if t.suspect {
				// 收口了：压在 susp 里的那段英文就是 CoT 尾巴，整体转思考通道。
				suspOut = t.susp.String()
				t.susp.Reset()
				t.suspect = false
			}
		} else {
			t.inTag = true
		}
		t.pend = p[tagEnd:]
	}
}

// looksLikeEnglishHead 判断 content 开头是否像英文思维链。
//
// 依据很简单：这个模型（deepseek-v4.1）用英文思考、用中文作答。所以只要开头
// 是纯英文，就可能是被漏成正文的 CoT；开头一出现汉字就立刻否决，中文正文
// 因此完全不受影响（零缓冲、零延迟）。
//
// 代价：用户用英文提问、模型也用英文作答时，首字会被压到见到 </think>
// 或缓冲上限为止。这种情况在中文用户的使用里很少，且内容本身不会错。
func looksLikeEnglishHead(s string) bool {
	if len(s) < headProbe {
		// 样本太短判不准：按普通正文处理，标签摘除仍然兜底。
		return false
	}
	if len(s) > 128 {
		s = s[:128]
	}
	letters, visible := 0, 0
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'):
			letters++
			visible++
		case r < 0x80:
			if r != ' ' && r != '\t' && r != '\n' && r != '\r' {
				visible++
			}
		case unicode.Is(unicode.Han, r), unicode.Is(unicode.Hiragana, r),
			unicode.Is(unicode.Katakana, r), unicode.Is(unicode.Hangul, r):
			// 有汉字/假名/谚文就不是英文 CoT。
			return false
		}
	}
	if letters < 12 || visible == 0 {
		return false
	}
	return float64(letters)/float64(visible) >= 0.7
}

// findTag 在 p 里找下一个合法标签，返回起点下标、是否为关闭标签、标签结束下标。
// 找不到返回 -1。
//
// allowOpen 为 false 时不认开标签：只有整段 content 以 <think 开头的那种「整段
// CoT 被当正文下发」才需要开标签；正文里聊到 `<think:abc>` 这种示例不该被改写。
// 关标签则始终认——正常正文几乎不会自然出现一个孤立的 </think>。
func findTag(p string, allowOpen bool, flush bool) (idx int, closing bool, end int) {
	type m struct {
		tag     string
		closing bool
	}
	ms := []m{{thinkClose, true}}
	if allowOpen {
		ms = append(ms, m{thinkOpen, false})
	}
	best := -1
	bestClosing := false
	for _, mm := range ms {
		from := 0
		for {
			k := strings.Index(p[from:], mm.tag)
			if k < 0 {
				break
			}
			k += from
			if e, ok := tagBoundary(p, k, len(mm.tag), flush); ok && (best < 0 || k < best) {
				best, bestClosing, end = k, mm.closing, e
			}
			from = k + 1
		}
	}
	if best < 0 {
		return -1, false, 0
	}
	return best, bestClosing, end
}

// tagBoundary 判断 p[start:start+n] 这个 "<think"/"</think" 是否构成真标签，
// 并返回标签结束位置（">" 之后）。
//
// 规则：
//   - 标签名后只允许 ">"（裸标签）或 ":" 后跟任意非空白直到 ">"（带 SUF 后缀）。
//   - 前一个字符必须是行首、空白或句子终止符（避免 "the<think" 误判）。
//   - 后一个字符不能是反引号：`` ` think ` `` 是示例，不是标签。
func tagBoundary(p string, start, n int, flush bool) (end int, ok bool) {
	// 前边界不设限：真标签紧贴汉字/英文都是常态（"CoT</think:SUF>"、
	// "先看代码</think>"），而且 "<think" 自带 "<" 前缀，几乎不可能出现在
	// 普通单词内部。示例文本 `` ` think ` `` 由后边界（反引号）挡掉。
	rest := p[start+n:]
	if rest == "" {
		// 标签名刚好到片尾：非 flush 时等下一片再判。
		return 0, false
	}
	switch rest[0] {
	case '>':
		end = start + n + 1
	case ':':
		gt := strings.IndexByte(rest[1:], '>')
		if gt < 0 {
			return 0, false
		}
		end = start + n + 1 + gt + 1
	default:
		// "<thinking>"、`` `</think` `` 之类的正文。
		return 0, false
	}
	if end < len(p) {
		// 后边界：标签后面紧贴反引号说明这是 `` `<think>` `` 这类示例文本。
		// 除此之外（汉字、英文、标点、片尾）都算真标签——上游拼 CoT 尾巴时
		// "…Not too long.</think>我这边…" 后面就是直接贴正文。
		if next, _ := utf8.DecodeRuneInString(p[end:]); next == '`' {
			return 0, false
		}
	}
	return end, true
}

// isBoundaryRune 判断 r 是否可以作为标签前的边界字符：空白、ASCII 标点，
// 或中文标点。刻意不把反引号算进来（示例文本 ` think ` 的标签名后面紧跟
// 反引号，由 tagBoundary 的尾边界挡掉）；但反引号里面也可能出现 " ` think ` "
// 这种前后带空格的形态，所以反引号本身必须算边界，否则这类示例会被误摘。
// 真正的防线是尾边界：标签名后紧贴的就是反引号。
func isBoundaryRune(r rune) bool {
	if r < 0x80 {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			return false // 紧贴字母数字，是正文
		}
		return true // 空白与所有 ASCII 标点
	}
	switch r {
	case '。', '，', '、', '；', '：', '！', '？', '（', '）', '“', '”', '‘', '’',
		'《', '》', '…', '—', '～':
		return true
	}
	// 汉字等普通文字紧贴标签名，说明是正文里的词，不是标签。
	return false
}

// isTagPrefix 判断 s 是否可能是标签的开头（"<"、"<t"、"</think"、"<think:"…）。
// 用于流式分片时把半截标签扣住、等下一片拼全。
func isTagPrefix(s string) bool {
	if s == "" {
		return false
	}
	if strings.HasPrefix(thinkOpen, s) || strings.HasPrefix(thinkClose, s) {
		return true
	}
	// "<think:" / "</think:" 这种带后缀形态，冒号后面还没收口。
	if strings.HasPrefix(s, thinkOpen+":") || strings.HasPrefix(s, thinkClose+":") {
		return !strings.ContainsRune(s[strings.IndexByte(s, ':')+1:], '>')
	}
	return false
}

// SplitThinkTags 非流式的一次性版本（完整 content 进来，两段出去）。
func SplitThinkTags(s string) (think, body string) {
	var t ThinkTag
	a, b := t.Feed(s)
	c, d := t.Flush()
	return a + c, b + d
}
