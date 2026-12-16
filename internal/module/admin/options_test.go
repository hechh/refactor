package admin

import (
	"errors"
	"strings"
	"testing"
	"time"

	"platform-admin/framework/packet"
	"platform-admin/pkg/uerror"
)

func validOptionsRaw() map[string]any {
	return map[string]any{
		"feishu": map[string]any{
			"tenant_key":             "tenant_synthetic",
			"app_id":                 "cli_synthetic",
			"app_secret_ref":         "env:TEST_FEISHU_APP_SECRET",
			"verification_token_ref": "env:TEST_FEISHU_VERIFICATION_TOKEN",
			"encrypt_key_ref":        "env:TEST_FEISHU_ENCRYPT_KEY",
		},
		"review": map[string]any{
			"batch_size":     100,
			"batch_timeout":  "30s",
			"query_timeout":  "5s",
			"retry_limit":    2,
			"retry_interval": "1s",
			"budget":         "10m",
		},
	}
}

func validOptions() *Options {
	return &Options{
		Feishu: FeishuOptions{
			TenantKey:            "tenant_synthetic",
			AppID:                "cli_synthetic",
			AppSecretRef:         "env:TEST_FEISHU_APP_SECRET",
			VerificationTokenRef: "env:TEST_FEISHU_VERIFICATION_TOKEN",
			EncryptKeyRef:        "env:TEST_FEISHU_ENCRYPT_KEY",
		},
		Review: ReviewOptions{
			BatchSize:     100,
			BatchTimeout:  30 * time.Second,
			QueryTimeout:  5 * time.Second,
			RetryLimit:    2,
			RetryInterval: time.Second,
			Budget:        10 * time.Minute,
		},
	}
}

func requireOptionsError(t *testing.T, err error, wantField string, forbidden ...string) {
	t.Helper()

	if err == nil {
		t.Fatalf("期望配置校验失败并指出字段 %s，实际 got err=nil", wantField)
	}
	var gotErr *uerror.UError
	if !errors.As(err, &gotErr) {
		t.Fatalf("错误类型 got %T，期望 *uerror.UError: %v", err, err)
	}
	if got := gotErr.GetCode(); got != int32(packet.ErrorCode_UNKNOWN) {
		t.Errorf("错误码 got %d，期望 %d", got, int32(packet.ErrorCode_UNKNOWN))
	}
	if !strings.Contains(err.Error(), wantField) {
		t.Errorf("错误信息 got %q，期望包含字段路径 %q", err.Error(), wantField)
	}
	for _, secret := range forbidden {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("错误信息泄漏了敏感值: got %q，不应包含 %q", err.Error(), secret)
		}
	}
}

// Test_ParseOptions_Valid 验证合法 admin 片段归一化及预算边界允许场景。
func Test_ParseOptions_Valid(t *testing.T) {
	t.Run("[BR-07] 合法片段归一化后返回具体字段值", func(t *testing.T) {
		raw := validOptionsRaw()
		feishu := raw["feishu"].(map[string]any)
		feishu["tenant_key"] = "  tenant_synthetic  "
		feishu["app_secret_ref"] = "  env:TEST_FEISHU_APP_SECRET  "
		review := raw["review"].(map[string]any)
		review["budget"] = " 10m "

		options, err := ParseOptions(raw)
		if err != nil {
			t.Fatalf("解析合法 admin 片段失败: %v", err)
		}
		if options.Feishu.TenantKey != "tenant_synthetic" {
			t.Errorf("Feishu.TenantKey got %q，期望 %q", options.Feishu.TenantKey, "tenant_synthetic")
		}
		if options.Feishu.AppSecretRef != "env:TEST_FEISHU_APP_SECRET" {
			t.Errorf("Feishu.AppSecretRef got %q，期望去空白后的引用", options.Feishu.AppSecretRef)
		}
		if options.Review != (ReviewOptions{
			BatchSize:     100,
			BatchTimeout:  30 * time.Second,
			QueryTimeout:  5 * time.Second,
			RetryLimit:    2,
			RetryInterval: time.Second,
			Budget:        10 * time.Minute,
		}) {
			t.Errorf("Review got %+v，期望解析出合成参数对应的具体值", options.Review)
		}
	})

	t.Run("[BR-07] 复核预算等于 15 分钟上限时允许", func(t *testing.T) {
		raw := validOptionsRaw()
		raw["review"].(map[string]any)["budget"] = "15m"
		options, err := ParseOptions(raw)
		if err != nil {
			t.Fatalf("等于 15 分钟上限的预算被拒绝: %v", err)
		}
		if options.Review.Budget != 15*time.Minute {
			t.Errorf("Review.Budget got %s，期望 %s", options.Review.Budget, 15*time.Minute)
		}
	})

	t.Run("[BR-07] 复核预算小于 15 分钟上限时允许", func(t *testing.T) {
		raw := validOptionsRaw()
		raw["review"].(map[string]any)["budget"] = "14m59s"
		options, err := ParseOptions(raw)
		if err != nil {
			t.Fatalf("小于 15 分钟上限的预算被拒绝: %v", err)
		}
		if options.Review.Budget != 14*time.Minute+59*time.Second {
			t.Errorf("Review.Budget got %s，期望 %s", options.Review.Budget, 14*time.Minute+59*time.Second)
		}
	})

	t.Run("[BR-07] 重试最坏耗时等于批次超时时允许", func(t *testing.T) {
		raw := validOptionsRaw()
		review := raw["review"].(map[string]any)
		review["batch_timeout"] = "40s"
		review["query_timeout"] = "10s"
		review["retry_limit"] = 2
		review["retry_interval"] = "5s"

		options, err := ParseOptions(raw)
		if err != nil {
			t.Fatalf("最坏重试耗时等于批次超时的配置被拒绝: %v", err)
		}
		if options.Review.BatchTimeout != 40*time.Second {
			t.Errorf("Review.BatchTimeout got %s，期望 %s", options.Review.BatchTimeout, 40*time.Second)
		}
	})

	t.Run("[BR-07] 重试次数为零时允许且无重试间隔", func(t *testing.T) {
		raw := validOptionsRaw()
		review := raw["review"].(map[string]any)
		review["retry_limit"] = 0
		review["retry_interval"] = "0s"
		review["query_timeout"] = "30s"

		options, err := ParseOptions(raw)
		if err != nil {
			t.Fatalf("不重试的合法预算被拒绝: %v", err)
		}
		if options.Review.RetryLimit != 0 || options.Review.RetryInterval != 0 {
			t.Errorf(
				"Review.RetryLimit/RetryInterval got %d/%s，期望 0/0",
				options.Review.RetryLimit,
				options.Review.RetryInterval,
			)
		}
	})
}

// Test_ParseOptions_RejectsInvalid 验证非法 admin 片段、缺依赖与错误脱敏。
func Test_ParseOptions_RejectsInvalid(t *testing.T) {
	cases := []struct {
		name      string
		mutate    func(raw map[string]any)
		wantField string
		forbidden []string
	}{
		{
			name: "[BR-07] 复核预算超过 15 分钟上限",
			mutate: func(raw map[string]any) {
				raw["review"].(map[string]any)["budget"] = "15m1s"
			},
			wantField: "admin.review.budget",
		},
		{
			name: "[BR-07] 复核预算为零",
			mutate: func(raw map[string]any) {
				raw["review"].(map[string]any)["budget"] = "0s"
			},
			wantField: "admin.review.budget",
		},
		{
			name: "[BR-07] 复核预算为负数",
			mutate: func(raw map[string]any) {
				raw["review"].(map[string]any)["budget"] = "-1m"
			},
			wantField: "admin.review.budget",
		},
		{
			name: "[BR-07] 批次超时超过复核总预算",
			mutate: func(raw map[string]any) {
				raw["review"].(map[string]any)["budget"] = "20s"
			},
			wantField: "admin.review.batch_timeout",
		},
		{
			name: "[BR-07] 单次查询超时超过批次超时",
			mutate: func(raw map[string]any) {
				raw["review"].(map[string]any)["query_timeout"] = "31s"
			},
			wantField: "admin.review.query_timeout",
		},
		{
			name: "[BR-07] 最坏重试耗时超过批次超时",
			mutate: func(raw map[string]any) {
				raw["review"].(map[string]any)["retry_interval"] = "8s"
			},
			wantField: "admin.review.retry_interval",
		},
		{
			name: "[BR-07] 批次大小为 0",
			mutate: func(raw map[string]any) {
				raw["review"].(map[string]any)["batch_size"] = 0
			},
			wantField: "admin.review.batch_size",
		},
		{
			name: "[BR-07] 批次超时为负数",
			mutate: func(raw map[string]any) {
				raw["review"].(map[string]any)["batch_timeout"] = "-1s"
			},
			wantField: "admin.review.batch_timeout",
		},
		{
			name: "[BR-07] 单次查询超时为零",
			mutate: func(raw map[string]any) {
				raw["review"].(map[string]any)["query_timeout"] = "0s"
			},
			wantField: "admin.review.query_timeout",
		},
		{
			name: "[BR-07] 重试次数为负数",
			mutate: func(raw map[string]any) {
				raw["review"].(map[string]any)["retry_limit"] = -1
			},
			wantField: "admin.review.retry_limit",
		},
		{
			name: "[BR-07] 重试间隔为负数",
			mutate: func(raw map[string]any) {
				raw["review"].(map[string]any)["retry_interval"] = "-1s"
			},
			wantField: "admin.review.retry_interval",
		},
		{
			name: "[BR-07] 缺失飞书片段",
			mutate: func(raw map[string]any) {
				delete(raw, "feishu")
			},
			wantField: "admin.feishu",
		},
		{
			name: "[BR-07] 缺失复核片段",
			mutate: func(raw map[string]any) {
				delete(raw, "review")
			},
			wantField: "admin.review",
		},
		{
			name: "[BR-20] 飞书密钥引用写入明文时不回显该值",
			mutate: func(raw map[string]any) {
				raw["feishu"].(map[string]any)["app_secret_ref"] = "plain-feishu-secret"
			},
			wantField: "admin.feishu.app_secret_ref",
			forbidden: []string{"plain-feishu-secret"},
		},
		{
			name: "[BR-20] 飞书验签令牌引用缺失",
			mutate: func(raw map[string]any) {
				delete(raw["feishu"].(map[string]any), "verification_token_ref")
			},
			wantField: "admin.feishu.verification_token_ref",
		},
		{
			name: "[BR-20] 飞书应用密钥引用缺失",
			mutate: func(raw map[string]any) {
				delete(raw["feishu"].(map[string]any), "app_secret_ref")
			},
			wantField: "admin.feishu.app_secret_ref",
		},
		{
			name: "[BR-20] 飞书引用 env 名称非法时不回显引用",
			mutate: func(raw map[string]any) {
				raw["feishu"].(map[string]any)["encrypt_key_ref"] = "env:1BAD"
			},
			wantField: "admin.feishu.encrypt_key_ref",
			forbidden: []string{"1BAD"},
		},
		{
			name: "[BR-07] 未知复核配置项被拒绝",
			mutate: func(raw map[string]any) {
				raw["review"].(map[string]any)["budget_seconds"] = "600"
			},
			wantField: "admin.review.budget_seconds",
		},
		{
			name: "[BR-07] 非法时长不回显原始值",
			mutate: func(raw map[string]any) {
				raw["review"].(map[string]any)["budget"] = "secret-duration-value"
			},
			wantField: "admin.review.budget",
			forbidden: []string{"secret-duration-value"},
		},
		{
			name: "[BR-07] 非法整数不回显原始值",
			mutate: func(raw map[string]any) {
				raw["review"].(map[string]any)["batch_size"] = "secret-int-value"
			},
			wantField: "admin.review.batch_size",
			forbidden: []string{"secret-int-value"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := validOptionsRaw()
			tc.mutate(raw)
			_, err := ParseOptions(raw)
			requireOptionsError(t, err, tc.wantField, tc.forbidden...)
		})
	}

	t.Run("[BR-07] nil 配置片段被拒绝", func(t *testing.T) {
		_, err := ParseOptions(nil)
		requireOptionsError(t, err, "admin")
	})
}

// Test_Validate_DirectOptions 验证直接构造 Options 时的不变量与敏感值脱敏。
func Test_Validate_DirectOptions(t *testing.T) {
	cases := []struct {
		name      string
		mutate    func(options *Options)
		wantField string
		forbidden []string
	}{
		{
			name: "[BR-07] 已归一化的直接构造选项通过校验",
		},
		{
			name: "[BR-07] 直接构造的预算超过 15 分钟上限",
			mutate: func(options *Options) {
				options.Review.Budget = 15*time.Minute + time.Second
			},
			wantField: "admin.review.budget",
		},
		{
			name: "[BR-07] 直接构造的预算为零",
			mutate: func(options *Options) {
				options.Review.Budget = 0
			},
			wantField: "admin.review.budget",
		},
		{
			name: "[BR-07] 直接构造的最坏重试耗时超过批次超时",
			mutate: func(options *Options) {
				options.Review.RetryInterval = 20 * time.Second
			},
			wantField: "admin.review.retry_interval",
		},
		{
			name: "[BR-07] 直接构造的租户键未归一化",
			mutate: func(options *Options) {
				options.Feishu.TenantKey = " tenant_synthetic "
			},
			wantField: "admin.feishu.tenant_key",
		},
		{
			name: "[BR-20] 直接构造的明文引用不回显",
			mutate: func(options *Options) {
				options.Feishu.AppSecretRef = "plain-feishu-secret"
			},
			wantField: "admin.feishu.app_secret_ref",
			forbidden: []string{"plain-feishu-secret"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			options := validOptions()
			if tc.mutate != nil {
				tc.mutate(options)
			}
			err := options.Validate()
			if tc.wantField == "" {
				if err != nil {
					t.Fatalf("直接构造的有效选项校验失败: %v", err)
				}
				return
			}
			requireOptionsError(t, err, tc.wantField, tc.forbidden...)
		})
	}

	t.Run("[BR-07] nil 选项对象被拒绝", func(t *testing.T) {
		var options *Options
		requireOptionsError(t, options.Validate(), "配置选项")
	})
}

// Test_ParseOptions_InvalidBudgetDoesNotReachAssembly 验证非法预算不会触发后续装配调用。
func Test_ParseOptions_InvalidBudgetDoesNotReachAssembly(t *testing.T) {
	cases := []struct {
		name       string
		budget     string
		wantErr    bool
		wantCalls  int
		wantBudget time.Duration
	}{
		{
			name:      "[BR-07] 超过 15 分钟上限的预算不进入装配",
			budget:    "15m1s",
			wantErr:   true,
			wantCalls: 0,
		},
		{
			name:      "[BR-07] 零预算不进入装配",
			budget:    "0s",
			wantErr:   true,
			wantCalls: 0,
		},
		{
			name:       "[BR-07] 合法预算才调用装配",
			budget:     "15m",
			wantErr:    false,
			wantCalls:  1,
			wantBudget: 15 * time.Minute,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := validOptionsRaw()
			raw["review"].(map[string]any)["budget"] = tc.budget

			assembleCalls := 0
			assemble := func(options Options) {
				assembleCalls++
				if options.Review.Budget != tc.wantBudget {
					t.Errorf("装配收到 Budget got %s，期望 %s", options.Review.Budget, tc.wantBudget)
				}
			}

			options, err := ParseOptions(raw)
			if tc.wantErr {
				requireOptionsError(t, err, "admin.review.budget")
			} else {
				if err != nil {
					t.Fatalf("合法预算 got err=%v，期望允许", err)
				}
				assemble(options)
			}

			if assembleCalls != tc.wantCalls {
				t.Errorf("装配调用次数 got %d，期望 %d", assembleCalls, tc.wantCalls)
			}
		})
	}
}
