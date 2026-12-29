package server

import (
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/misakano7545/workbuddy2api-panel/internal/auth"
	"github.com/misakano7545/workbuddy2api-panel/internal/livecfg"
	"github.com/misakano7545/workbuddy2api-panel/internal/upstream"
)

// mixFake 假上游：GET /v3/config 返回带 ModelRateLimitCap 的 global 目录
// （免费 deepseek-v4.1-flash → 付费 deepseek-v4.1-flash-sg），POST chat 记下
// 出站 host 与 body。其余 GET（企业目录家族）一律 500，不影响 v3 主路。
type mixFake struct {
	mu     sync.Mutex
	hosts  []string
	bodies []string
}

func (f *mixFake) do(r *http.Request) (*http.Response, error) {
	if r.Method == http.MethodGet {
		if strings.HasSuffix(r.URL.Path, "/v3/config") {
			body := `{"code":0,"data":{"models":[` +
				`{"id":"deepseek-v4.1-flash","name":"DeepSeek-V4.1-Flash","maxInputTokens":200000,"maxOutputTokens":128000},` +
				`{"id":"deepseek-v4.1-flash-sg","name":"DeepSeek-V4.1-Flash SG","maxInputTokens":200000,"maxOutputTokens":128000}],` +
				`"agents":[{"name":"cli","models":["deepseek-v4.1-flash"]}],` +
				`"productFeaturesConfig":{"ModelRateLimitCap":{"lines":[` +
				`{"freeId":"deepseek-v4.1-flash","paidId":"deepseek-v4.1-flash-sg"}]}}}}`
			return &http.Response{StatusCode: 200,
				Header: http.Header{"Content-Type": []string{"application/json"}},
				Body:   io.NopCloser(strings.NewReader(body))}, nil
		}
		return &http.Response{StatusCode: 500,
			Header: http.Header{"Content-Type": []string{"text/plain"}},
			Body:   io.NopCloser(strings.NewReader("no"))}, nil
	}
	raw, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.hosts = append(f.hosts, r.URL.Host)
	f.bodies = append(f.bodies, string(raw))
	f.mu.Unlock()
	return &http.Response{StatusCode: 200,
		Header: http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:   io.NopCloser(strings.NewReader(sseOK))}, nil
}

func (f *mixFake) last() (host, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.hosts) == 0 {
		return "", ""
	}
	return f.hosts[len(f.hosts)-1], f.bodies[len(f.bodies)-1]
}

func (f *mixFake) reset() {
	f.mu.Lock()
	f.hosts, f.bodies = nil, nil
	f.mu.Unlock()
}

// TestBareRealmMixPrefersGlobalFreeThenPaidVariant 锁定 mix 档的核心行为：
// 国际免费有可接号 → global 免费；免费模型被冷却后 → global 付费变体
// （body 里的 model 同步改写为 deepseek-v4.1-flash-sg），而不是回落到 cn。
func TestBareRealmMixPrefersGlobalFreeThenPaidVariant(t *testing.T) {
	prev := auth.GlobalEnabled()
	auth.SetGlobalEnabled(true)
	defer auth.SetGlobalEnabled(prev)
	resetDynamicModelsCache()

	f := &mixFake{}
	fakeHTTP := &http.Client{Transport: roundTripFunc(f.do)}
	up := &upstream.Client{
		HTTP:           fakeHTTP,
		ChatHTTP:       fakeHTTP,
		ChatBaseGlobal: "https://gl.example",
		ChatBaseCN:     "https://cn.example",
		BillingBaseCN:  "https://cn.example",
		GlobalEnabled:  true,
	}

	p := testPoolWith(&auth.Auth{UID: "g1", AccessToken: "at", ExpiresAt: 9999999999, Domain: "www.workbuddy.ai"})
	names := up.FetchGlobalModels(p.AuthByUID("g1"))
	foundFree := false
	for _, n := range names {
		if n == "deepseek-v4.1-flash" {
			foundFree = true
		}
	}
	if !foundFree {
		t.Fatalf("global 目录探测未拿到 deepseek-v4.1-flash: %v", names)
	}
	paid := up.PaidVariantModels("global")
	if len(paid) == 0 || paid[0].ID != "deepseek-v4.1-flash-sg" {
		t.Fatalf("global 付费变体未留存: %+v", paid)
	}

	h := NewHandler(Config{
		Pool: p, Upstream: up, GlobalEnabled: true,
		Live: livecfg.New(livecfg.Snapshot{BareRealm: "mix"}),
	})

	// 1) 国际免费可用：优先 global 免费。
	postModel(t, h, "deepseek-v4.1-flash")
	host, sent := f.last()
	if host != "gl.example" {
		t.Fatalf("免费可用时应走 global，host=%s", host)
	}
	if got := sentModel(t, sent); got != "deepseek-v4.1-flash" {
		t.Fatalf("免费档出站 model=%q want deepseek-v4.1-flash", got)
	}

	// 2) 把免费模型打成冷却（模拟免费额度耗尽后的不可接号状态）。
	p.CooldownSoftForModel("g1", time.Minute, time.Now().Add(time.Minute), "deepseek-v4.1-flash", "test")
	if n, _ := p.CapacityForModel("deepseek-v4.1-flash", "global"); n != 0 {
		t.Fatalf("免费模型冷却后 global 可接号应=0，得到 %d", n)
	}
	if n, _ := p.CapacityForModel("deepseek-v4.1-flash-sg", "global"); n == 0 {
		t.Fatalf("global 付费变体应仍可接号")
	}

	f.reset()
	postModel(t, h, "deepseek-v4.1-flash")
	host, sent = f.last()
	if host != "gl.example" {
		t.Fatalf("免费不可用后应走 global 付费变体，host=%s", host)
	}
	if got := sentModel(t, sent); got != "deepseek-v4.1-flash-sg" {
		t.Fatalf("付费变体出站 model=%q want deepseek-v4.1-flash-sg", got)
	}
}
