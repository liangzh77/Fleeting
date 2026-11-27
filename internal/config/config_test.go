package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/liangzh77/fleeting/internal/auth"
)

func TestTimezoneAndCalendarBoundaries(t *testing.T) {
	shanghai, _ := time.LoadLocation("Asia/Shanghai")
	losAngeles, _ := time.LoadLocation("America/Los_Angeles")
	cases := []struct {
		value    string
		location string
		want     string
	}{
		{"2026-10-06T15:59:59Z", "Asia/Shanghai", "2026-10-06"},
		{"2026-10-06T16:00:00Z", "Asia/Shanghai", "2026-10-07"},
		{"2026-10-07T00:00:00Z", "America/Los_Angeles", "2026-10-06"},
	}
	for _, item := range cases {
		location := shanghai
		if item.location == "America/Los_Angeles" {
			location = losAngeles
		}
		parsed, err := time.Parse(time.RFC3339, item.value)
		if err != nil {
			t.Fatal(err)
		}
		if got := LocalDate(parsed, location); got != item.want {
			t.Errorf("LocalDate(%s, %s)=%s want %s", item.value, item.location, got, item.want)
		}
	}
}

func TestValidDayAndMonth(t *testing.T) {
	if ValidDay("2026-02-30") {
		t.Error("2026-02-30 must be invalid")
	}
	if !ValidDay("2024-02-29") {
		t.Error("2024-02-29 must be valid")
	}
	if ValidDay("2026-2-3") || ValidDay("") {
		t.Error("bad day accepted")
	}
	if !ValidMonth("2026-10") || ValidMonth("2026-13") || ValidMonth("2026-1") {
		t.Error("month validation mismatch")
	}
	if Yesterday("2026-01-01") != "2025-12-31" ||
		Yesterday("2024-03-01") != "2024-02-29" ||
		Yesterday("2026-03-01") != "2026-02-28" {
		t.Error("yesterday boundary mismatch")
	}
}

func TestParseExtraBody(t *testing.T) {
	if body, err := ParseExtraBody(""); err != nil || body != nil {
		t.Fatalf("empty: %v %v", body, err)
	}
	body, err := ParseExtraBody(`{"enable_thinking":false,"reasoning_effort":"low"}`)
	if err != nil || body["enable_thinking"] != false {
		t.Fatalf("valid body: %v %v", body, err)
	}
	bad := []string{
		"not-json", "[]", "null", "false",
		`{"x":"` + strings.Repeat("x", 2000) + `"}`,
	}
	for _, key := range []string{"model", "messages", "stream", "tools", "tool_choice", "response_format", "max_tokens", "max_completion_tokens", "__proto__", "constructor", "prototype"} {
		bad = append(bad, `{"`+key+`":false}`)
	}
	for _, value := range bad {
		if _, err := ParseExtraBody(value); err == nil {
			t.Errorf("accepted invalid extra body: %s", value)
		}
	}
}

func TestLoadConfigPrecedenceAndValidation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	file := map[string]any{
		"origin":       "http://localhost:3000",
		"timezone":     "Asia/Shanghai",
		"database":     filepath.Join(dir, "db.sqlite"),
		"passwordHash": "scrypt:0123456789abcdef0123456789abcdef:00000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000",
		"llm": map[string]any{
			"baseUrl":         "https://example.invalid/v1",
			"apiKey":          "key",
			"model":           "model",
			"reasoningEffort": "off",
			"extraBody":       `{"thinking":{"type":"disabled"}}`,
		},
	}
	encoded, _ := json.Marshal(file)
	if err := os.WriteFile(path, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FLEETING_CONFIG", path)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Origin != "http://localhost:3000" || cfg.LLM.ReasoningEffort != "off" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	if cfg.LLM.ExtraBody["thinking"] == nil {
		t.Fatal("extraBody not parsed")
	}
	t.Setenv("LLM_REASONING_EFFORT", "")
	t.Setenv("LLM_EXTRA_BODY", "")
	cfg, err = Load()
	if err != nil || cfg.LLM.ReasoningEffort != "" || cfg.LLM.ExtraBody != nil {
		t.Fatalf("empty env override failed: %+v %v", cfg, err)
	}
	for _, origin := range []string{"https://example.com/", "https://example.com/path", "http://example.com", "ftp://localhost"} {
		file["origin"] = origin
		encoded, _ = json.Marshal(file)
		_ = os.WriteFile(path, encoded, 0o600)
		if _, err := Load(); err == nil {
			t.Errorf("origin %q should be rejected", origin)
		}
	}
}

func TestMigratePassword(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	raw := `{"origin":"http://localhost:3000","password":"one-time-pass","llm":{"model":"m"}}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	changed, err := MigratePassword(path)
	if err != nil || !changed {
		t.Fatalf("migrate: %v %v", changed, err)
	}
	content, _ := os.ReadFile(path)
	if strings.Contains(string(content), "one-time-pass") {
		t.Fatal("plaintext password still present")
	}
	var file map[string]any
	if err := json.Unmarshal(content, &file); err != nil {
		t.Fatal(err)
	}
	hash, _ := file["passwordHash"].(string)
	if !auth.VerifyPassword("one-time-pass", hash) {
		t.Fatal("migrated hash does not verify")
	}
	if _, ok := file["password"]; ok {
		t.Fatal("password key not removed")
	}
	if !strings.HasSuffix(string(content), "\n") {
		t.Fatal("missing trailing newline")
	}
	info, _ := os.Stat(path)
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("permissions %o", info.Mode().Perm())
	}
	t.Setenv("PASSWORD_HASH", "scrypt:...")
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := MigratePassword(path); err == nil {
		t.Fatal("PASSWORD_HASH + file password must fail")
	}
}

func routeConfig(rows string) Config {
	c := Config{
		Origin: "http://localhost:3000", Timezone: "Asia/Shanghai", Database: ":memory:",
		LLM: LLM{
			BaseURL: "https://ollama.example/v1", APIKey: "ollama-key",
			Model: "ollama-model", ReasoningEffort: "none", Timezone: "Asia/Shanghai",
		},
	}
	routes, err := ParseRoutes([]byte(rows))
	if err != nil {
		panic(err)
	}
	c.LLM.Routes = routes
	return c
}

// beijing builds an instant from a Beijing wall clock so the test does not
// depend on the machine timezone.
func beijing(hour, minute int) time.Time {
	return time.Date(2026, 11, 27, hour, minute, 0, 0, time.FixedZone("CST", 8*3600))
}

func TestProviderAtWindowBoundaries(t *testing.T) {
	c := routeConfig(`[{"from":"20:00","to":"02:00","provider":{
		"baseUrl":"https://deepseek.example","apiKey":"deepseek-key","model":"deepseek-model","reasoningEffort":"none"}}]`)
	cases := []struct {
		hour, minute int
		want         string
	}{
		{19, 59, "ollama-model"},
		{20, 0, "deepseek-model"},
		{23, 59, "deepseek-model"},
		{0, 0, "deepseek-model"},
		{1, 59, "deepseek-model"},
		{2, 0, "ollama-model"},
		{12, 0, "ollama-model"},
	}
	for _, item := range cases {
		got := c.ProviderAt(beijing(item.hour, item.minute))
		if got.Model != item.want {
			t.Errorf("%02d:%02d 选中 %s，期望 %s", item.hour, item.minute, got.Model, item.want)
		}
		if got.BaseURL == "" || got.APIKey == "" {
			t.Errorf("%02d:%02d 提供商字段不完整", item.hour, item.minute)
		}
	}
	if provider := c.ProviderAt(beijing(21, 0)); provider.BaseURL != "https://deepseek.example" || provider.ReasoningEffort != "none" {
		t.Errorf("20:00–02:00 应整体使用 DeepSeek 提供商，得到 %+v", provider)
	}
	if provider := c.ProviderAt(beijing(21, 0)); len(provider.Routes) != 0 {
		t.Error("返回的提供商不应带上路由表")
	}
}

func TestProviderAtUsesConfiguredTimezone(t *testing.T) {
	c := routeConfig(`[{"from":"20:00","to":"02:00","provider":{
		"baseUrl":"https://deepseek.example","apiKey":"k","model":"deepseek-model"}}]`)
	// 12:00 UTC = 20:00 北京；路由时区改成 UTC 后该时刻不再是 20:00。
	c.LLM.Timezone = "UTC"
	if got := c.ProviderAt(beijing(20, 0)).Model; got != "ollama-model" {
		t.Errorf("UTC 时区下 12:00Z 不该命中 20:00，得到 %s", got)
	}
	c.LLM.Timezone = "Asia/Shanghai"
	if got := c.ProviderAt(beijing(20, 0)).Model; got != "deepseek-model" {
		t.Errorf("北京时区下 20:00 应命中，得到 %s", got)
	}
	// 空 timezone 回退到应用时区。
	c.LLM.Timezone = ""
	if got := c.ProviderAt(beijing(20, 0)).Model; got != "deepseek-model" {
		t.Errorf("空时区应回退到应用时区，得到 %s", got)
	}
}

func TestProviderAtMultipleWindowsFirstMatchWins(t *testing.T) {
	c := routeConfig(`[
		{"from":"09:00","to":"10:00","provider":{"baseUrl":"https://a.example","apiKey":"a","model":"morning"}},
		{"from":"09:30","to":"11:00","provider":{"baseUrl":"https://b.example","apiKey":"b","model":"late-morning"}}
	]`)
	cases := map[int]string{8: "ollama-model", 9: "morning", 10: "late-morning", 11: "ollama-model"}
	for hour, want := range cases {
		if got := c.ProviderAt(beijing(hour, 0)).Model; got != want {
			t.Errorf("%02d:00 选中 %s，期望 %s", hour, got, want)
		}
	}
	if got := c.ProviderAt(beijing(9, 30)).Model; got != "morning" {
		t.Errorf("重叠窗口应先写的生效，得到 %s", got)
	}
}

func TestProviderAtWithoutRoutesKeepsLegacyBehaviour(t *testing.T) {
	c := routeConfig(`[]`)
	for _, hour := range []int{0, 12, 20, 23} {
		if got := c.ProviderAt(beijing(hour, 0)).Model; got != "ollama-model" {
			t.Errorf("%02d:00 无路由时应使用顶层提供商，得到 %s", hour, got)
		}
	}
}

func TestParseRoutesRejectsInvalidWithoutLeakingSecrets(t *testing.T) {
	cases := []string{
		`{}`,
		`null`,
		`[{"from":"8:00","to":"02:00","provider":{"baseUrl":"u","apiKey":"SENTINEL-KEY","model":"m"}}]`,
		`[{"from":"20:00","to":"20:00","provider":{"baseUrl":"u","apiKey":"SENTINEL-KEY","model":"m"}}]`,
		`[{"from":"20:00","to":"02:00"}]`,
		`[{"from":"20:00","to":"02:00","provider":{"baseUrl":"u","apiKey":"","model":"m"}}]`,
		`[{"from":"20:00","to":"02:00","provider":{"baseUrl":"u","apiKey":"SENTINEL-KEY","model":""}}]`,
		`[{"from":"20:00","to":"02:00","provider":{"baseUrl":"u","apiKey":"SENTINEL-KEY","model":"m","timezone":"Not/AZone"}}]`,
		`[{"from":"20:00","to":"02:00","provider":{"baseUrl":"u","apiKey":"SENTINEL-KEY","model":"m","extraBody":"{\"model\":\"x\"}"}}]`,
	}
	for _, raw := range cases {
		_, err := ParseRoutes([]byte(raw))
		if err == nil {
			t.Errorf("应该拒绝: %s", raw)
			continue
		}
		if strings.Contains(err.Error(), "SENTINEL-KEY") {
			t.Errorf("错误信息泄露了密钥: %v", err)
		}
	}
	tooMany := `[` + strings.Repeat(`{"from":"20:00","to":"02:00","provider":{"baseUrl":"u","apiKey":"k","model":"m"}},`, 8) +
		`{"from":"20:00","to":"02:00","provider":{"baseUrl":"u","apiKey":"k","model":"m"}}]`
	if _, err := ParseRoutes([]byte(tooMany)); err == nil {
		t.Error("超过 8 条应被拒绝")
	}
}
