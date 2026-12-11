package config

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoad_Environment_RejectsInsecureDeployment(t *testing.T) {
	t.Setenv("ADMIN_JWT_KEY", strings.Repeat("x", 32))
	for _, environment := range []string{"develop", "release"} {
		t.Run("[BR-09/AC-11] "+environment, func(t *testing.T) {
			t.Setenv("ADMIN_ENV", environment)
			cfg, err := Load(context.Background(), "../../assets/local/config.example.yaml")
			if cfg != nil || err == nil || !strings.Contains(err.Error(), "security.cookies.secure") {
				t.Fatalf("将不安全的本地 Cookie 配置用于部署应失败，实际：%v", err)
			}
		})
	}
}

func TestLoad(t *testing.T) {
	t.Setenv("ADMIN_ENV", "local")
	t.Setenv("ADMIN_JWT_KEY", strings.Repeat("x", 32))
	const local = "../../assets/local/config.example.yaml"
	original, err := os.ReadFile(local)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, path, wantCookie string }{
		{"local", local, "admin_refresh"},
		{"develop", "../../assets/develop/config.yaml", "__Secure-admin_refresh"},
		{"release", "../../assets/release/config.yaml", "__Secure-admin_refresh"},
	} {
		t.Run("[BR-10/AC-11] "+tc.name, func(t *testing.T) {
			t.Setenv("ADMIN_ENV", tc.name)
			cfg, err := Load(context.Background(), tc.path)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Security.Refresh.CookieName != tc.wantCookie || len(cfg.Security.JWT.Key) != 32 {
				t.Fatal("配置未解析 Cookie 名或注入密钥")
			}
			if cfg.Security.JWT.AccessTTL != 15*time.Minute || cfg.Security.Cookies.Secure == (tc.name == "local") {
				t.Fatal("配置未保留时长或环境安全策略")
			}
		})
	}
	for _, tc := range []struct{ name, old, replacement, want string }{
		{"未知键", "read_timeout:", "read_typo:", "read_typo"},
		{"JWT 和空闲边界相同", "access_ttl: 15m", "access_ttl: 30m", "access_ttl"},
		{"超过 30 秒偏差上限", "leeway: 30s", "leeway: 30001ms", "leeway"},
		{"拒绝 YAML 中的签名密钥", "${ADMIN_JWT_KEY}", strings.Repeat("x", 32), "security.jwt.key"},
		{"Nonce 窗口不足", "nonce_ttl: 6m", "nonce_ttl: 359s", "nonce_ttl"},
		{"Refresh Cookie 路径过宽", `cookie_path: "/api/v1/auth/refresh"`, `cookie_path: "/"`, "cookie_path"},
		{"非 Secure 不能使用前缀", `cookie_name: "admin_refresh"`, `cookie_name: "__Secure-admin_refresh"`, "cookie_name"},
		{"密码超过 bcrypt 上限", "password_max_bytes: 72", "password_max_bytes: 73", "password_max_bytes"},
		{"第二份配置", "trace:", "---\ntrace:", "仅允许一个"},
	} {
		t.Run("[BR-10/AC-11] "+tc.name, func(t *testing.T) {
			text := strings.Replace(string(original), tc.old, tc.replacement, 1)
			if text == string(original) {
				t.Fatal("夹具没有应用变体")
			}
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
			cfg, err := Load(context.Background(), path)
			if cfg != nil || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("应拒绝配置且定位 %q，实际：%v", tc.want, err)
			}
		})
	}
}
