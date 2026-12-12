package main

import (
	"path/filepath"
	"testing"
)

// 配置文件在安装目录、进程 CWD 是别处（计划任务 / wmic 拉起的典型情况）时，
// 相对数据路径必须锚定到配置文件旁边，而不是 CWD。
func TestAnchorRelativeDataPathsUsesConfigDir(t *testing.T) {
	cfg := &Config{}
	cfg.StateFile = "./data/state.json"
	cfg.Admin.AuditFile = "./data/admin_audit.log"

	cfgPath := filepath.Join(t.TempDir(), "config.json")
	anchorRelativeDataPaths(cfg, cfgPath)

	want := filepath.Join(filepath.Dir(cfgPath), "data", "state.json")
	if cfg.StateFile != want {
		t.Fatalf("StateFile=%q want=%q", cfg.StateFile, want)
	}
	if wantAudit := filepath.Join(filepath.Dir(cfgPath), "data", "admin_audit.log"); cfg.Admin.AuditFile != wantAudit {
		t.Fatalf("AuditFile=%q want=%q", cfg.Admin.AuditFile, wantAudit)
	}
}

// 已经是绝对路径的配置不能被改写（用户显式指定过位置）。
func TestAnchorRelativeDataPathsKeepsAbsolute(t *testing.T) {
	abs := filepath.Join(t.TempDir(), "elsewhere", "state.json")
	cfg := &Config{}
	cfg.StateFile = abs

	anchorRelativeDataPaths(cfg, filepath.Join(t.TempDir(), "config.json"))

	if cfg.StateFile != abs {
		t.Fatalf("绝对路径被改写: %q", cfg.StateFile)
	}
}

// 配置文件缺失（退回默认+env）时没有锚点，保持原样，不凭空造路径。
func TestAnchorRelativeDataPathsNoConfigPath(t *testing.T) {
	cfg := &Config{}
	cfg.StateFile = "./data/state.json"

	anchorRelativeDataPaths(cfg, "")

	if cfg.StateFile != "./data/state.json" {
		t.Fatalf("无配置路径时不该改写: %q", cfg.StateFile)
	}
}
