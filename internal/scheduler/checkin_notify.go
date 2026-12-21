package scheduler

import (
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/misakano7545/workbuddy2api-panel/internal/logfmt"
	"github.com/misakano7545/workbuddy2api-panel/internal/pool"
)

var (
	checkinNotifyMu     sync.Mutex
	checkinNotifyTimers = map[*Scheduler]*time.Timer{}
)

const defaultCheckinNotifyDelay = 10 * time.Minute

func checkinNotifyDelay() time.Duration {
	raw := strings.TrimSpace(os.Getenv("WB2A_CHECKIN_NOTIFY_DELAY"))
	if raw == "" {
		return defaultCheckinNotifyDelay
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < 0 {
		log.Printf("WARN: checkin-notify: invalid WB2A_CHECKIN_NOTIFY_DELAY %q, use %s", raw, defaultCheckinNotifyDelay)
		return defaultCheckinNotifyDelay
	}
	return d
}

// NotifyCheckinSummary 安排一次延迟的签到积分汇总通知。
// 延迟是为了等上游把签到/旅行等奖励真正入账；期间重复触发会重置计时，只发最后一条。
func (s *Scheduler) NotifyCheckinSummary() {
	if strings.TrimSpace(os.Getenv("WB2A_CHECKIN_NTFY_URL")) == "" {
		return
	}
	delay := checkinNotifyDelay()
	checkinNotifyMu.Lock()
	if old := checkinNotifyTimers[s]; old != nil {
		old.Stop()
	}
	var timer *time.Timer
	timer = time.AfterFunc(delay, func() {
		checkinNotifyMu.Lock()
		if checkinNotifyTimers[s] == timer {
			delete(checkinNotifyTimers, s)
		}
		checkinNotifyMu.Unlock()
		s.sendCheckinSummary()
	})
	checkinNotifyTimers[s] = timer
	checkinNotifyMu.Unlock()
	log.Printf("checkin-notify: summary scheduled in %s", delay)
}

// refreshBalancesForSummary 在发送前主动查一次各账号余额，避免用签到瞬间的旧快照。
func (s *Scheduler) refreshBalancesForSummary() map[string]bool {
	failed := map[string]bool{}
	expiringSoon := s.ExpiringSoonWindow()
	for _, st := range s.cfg.Pool.List() {
		a := s.cfg.Pool.AuthByUID(st.UID)
		if a == nil {
			continue
		}
		ok := false
		for attempt := 1; attempt <= 3; attempt++ {
			remain, total, expiring, earliestAt, earliestRemaining, buckets, err := s.cfg.Upstream.UserResourceSnapshot(a, expiringSoon)
			if err == nil {
				s.cfg.Pool.ReenableIfCredits(st.UID, remain, total)
				s.cfg.Pool.SetCreditsSnapshot(st.UID, pool.CreditsSnapshot{
					Remain:            remain,
					Total:             total,
					Expiring:          expiring,
					EarliestAt:        earliestAt,
					EarliestRemaining: earliestRemaining,
					ExpiryBuckets:     poolExpiryBuckets(buckets),
				})
				ok = true
				break
			}
			log.Printf("WARN: checkin-notify: balance refresh %s attempt %d/3: %v",
				logfmt.Label(st.UID, st.Nickname), attempt, err)
			if attempt < 3 {
				time.Sleep(time.Duration(attempt*3) * time.Second)
			}
		}
		if !ok {
			failed[st.UID] = true
		}
	}
	return failed
}

// sendCheckinSummary 刷新各账号余额并把汇总推到 ntfy。
func (s *Scheduler) sendCheckinSummary() {
	raw := strings.TrimSpace(os.Getenv("WB2A_CHECKIN_NTFY_URL"))
	if raw == "" {
		return
	}
	failed := s.refreshBalancesForSummary()
	statuses := s.cfg.Pool.List()
	if len(statuses) == 0 {
		return
	}
	var b strings.Builder
	var avail, quota int64
	for _, st := range statuses {
		avail += st.Credits
		quota += st.CreditsTotal
		label := logfmt.Label(st.UID, st.Nickname)
		if failed[st.UID] {
			label += "*"
		}
		fmt.Fprintf(&b, "%s：可用 %d / 总额 %d\n", label, st.Credits, st.CreditsTotal)
	}
	title := "今日签到积分 · " + time.Now().Format("01-02 15:04")
	body := fmt.Sprintf("签到积分（%d 个账号）：\n%s合计：可用 %d / 总额 %d", len(statuses), b.String(), avail, quota)
	if len(failed) > 0 {
		body += fmt.Sprintf("\n\n注：带 * 的 %d 个账号本次余额刷新失败，显示的是上次已知值。", len(failed))
	}
	if err := pushCheckinNtfy(raw, title, body); err != nil {
		log.Printf("WARN: checkin-notify: %v", err)
		return
	}
	log.Printf("checkin-notify: sent summary (%d accounts, avail=%d total=%d)", len(statuses), avail, quota)
}

func pushCheckinNtfy(raw, title, body string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("bad url: %w", err)
	}
	q := u.Query()
	q.Set("title", title)
	q.Set("priority", "3")
	q.Set("tags", "white_check_mark")
	u.RawQuery = q.Encode()

	req, err := http.NewRequest(http.MethodPost, u.String(), strings.NewReader(body))
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "text/plain; charset=utf-8")
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return fmt.Errorf("post: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("ntfy HTTP %d", resp.StatusCode)
	}
	return nil
}
