// Package pilot coordinates repository maintenance jobs for a single operator.
package pilot

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"forgepilot/internal/agent"
	"forgepilot/internal/forge"
)

type Repo struct {
	Workers      int      `json:"workers,omitempty"`
	DailyUSD     float64  `json:"daily_usd,omitempty"`
	Name         string   `json:"name"`
	Base         string   `json:"base"`
	Paths        []string `json:"paths"`
	ExcludePaths []string `json:"exclude_paths,omitempty"`
	Image        string   `json:"test_image"`
	Command      []string `json:"test_command"`
}
type Config struct {
	ModelConcurrency int              `json:"model_concurrency,omitempty"`
	Mode             string           `json:"mode"`
	Listen           string           `json:"listen"`
	Data             string           `json:"data_dir"`
	Repos            []Repo           `json:"repositories"`
	RepoPolicies     RepoPolicies     `json:"repo_policies,omitempty"`
	Label            string           `json:"issue_label"`
	Workers          int              `json:"workers"`
	Daily            int              `json:"daily_tasks"`
	PRs              int              `json:"daily_prs"`
	Retries          int              `json:"max_retries"`
	Timeout          int              `json:"timeout_minutes"`
	ScanEvery        int              `json:"scan_minutes"`
	PollEvery        int              `json:"poll_minutes"`
	Scanners         []string         `json:"scanners"`
	Files            int              `json:"max_files"`
	Lines            int              `json:"max_lines"`
	Endpoint         string           `json:"model_endpoint"`
	Protocol         string           `json:"model_protocol,omitempty"`
	Model            string           `json:"model"`
	Reviewer         string           `json:"review_model"`
	Budget           float64          `json:"daily_usd"`
	InputPrice       float64          `json:"input_per_million_usd"`
	OutputPrice      float64          `json:"output_per_million_usd"`
	Approval         bool             `json:"require_approval"`
	Disabled         []string         `json:"disabled_repos"`
	Team             *AgentTeam       `json:"agents,omitempty"`
	PromptTemplates  []PromptTemplate `json:"prompt_templates,omitempty"`
	Providers        []Provider       `json:"model_providers,omitempty"`
	ModelRoutes      []ModelRoute     `json:"model_routes,omitempty"`
	activeRoute      *ModelRoute      // worker-local, never serialized
	Workflow         *Workflow        `json:"workflow,omitempty"`
	Sandbox          *agent.Sandbox   `json:"sandbox,omitempty"`

	// Optional deployment-only references, never the credential values.
	ModelKeyEnvs map[string][]string `json:"model_key_envs,omitempty"`
}

func Defaults() Config {
	return Config{Mode: "demo", Listen: "127.0.0.1:8080", Data: "data", Label: "forgepilot", Workers: 2, Daily: 20, PRs: 5, Retries: 2, Timeout: 20, PollEvery: 5, Files: 5, Lines: 300, Budget: 10, Scanners: []string{"issue", "todo", "duplicate", "missing_test"}}
}

var errConfigObject = errors.New("invalid configuration JSON, budget, price, routing field, duplicate fields or noncanonical field names")

// The wizard, deployment and settings overlays all decode into a config
// with defaults. Check budget tokens before float64 conversion loses them.
func (c *Config) UnmarshalJSON(raw []byte) error {
	if !configObject.Object(raw, 128) {
		return errConfigObject
	}
	type plain Config
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode((*plain)(c))
}

func ReadConfig(path string) (Config, error) {
	c := Defaults()
	if path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			return c, err
		}
		if err := json.Unmarshal(raw, &c); err != nil {
			return c, err
		}
	}
	if c.Mode == "demo" {
		c.Repos = []Repo{{Name: "demo/checkout", Base: "main", Paths: []string{"checkout/"}}}
	}
	return c, c.Validate()
}

// TestSlots must be called on the deployment configuration, before applying
// saved task concurrency overrides. Both sides of the IPC boundary use it.
func (c Config) TestSlots() int {
	if c.Sandbox != nil && c.Sandbox.Slots > 0 {
		return c.Sandbox.Slots
	}
	return c.Workers
}

func (c Config) Validate() error {
	if c.Mode != "demo" && c.Mode != "live" {
		return errors.New("mode must be demo or live")
	}
	_, port, err := net.SplitHostPort(c.Listen)
	if err != nil {
		return err
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 || strings.ContainsAny(c.Listen, " \t\r\n\x00") || strings.TrimSpace(c.Data) == "" || strings.ContainsAny(c.Data, "\r\n\x00") {
		return errors.New("请检查监听地址、端口与数据目录")
	}
	if err := c.Sandbox.Validate(); err != nil {
		return err
	}
	if c.Workers < 1 || c.Workers > 64 || c.Daily < 1 || c.PRs < 1 || c.Files < 1 || c.Files > 50 || c.Lines < 1 || c.Lines > 5000 || c.Timeout < 1 || c.Timeout > 180 || c.Budget <= 0 || c.ScanEvery < 0 || c.ScanEvery > 525600 || c.PollEvery < 1 || c.PollEvery > 525600 || c.Retries < 0 || c.Retries > 8 || c.Data == "" {
		return errors.New("invalid limits or data_dir")
	}
	if c.Daily > 1000000 || c.PRs > 1000000 || c.Budget > 1e9 || c.InputPrice > 1e9 || c.OutputPrice > 1e9 {
		return errors.New("每日任务和 PR 上限为一百万，金额上限为十亿美元")
	}
	for _, v := range []string{c.Label, c.Model, c.Reviewer} {
		if v != strings.TrimSpace(v) || len(v) > 256 || strings.ContainsAny(v, "\r\n\x00") {
			return errors.New("标签和模型名应为单行，最多 256 字节，不能含首尾空格")
		}
	}
	disabled := map[string]bool{}
	for _, name := range c.Disabled {
		if _, ok := c.repo(name); !ok || disabled[name] {
			return errors.New("停用列表包含未知或重复的仓库")
		}
		disabled[name] = true
	}
	scanners := map[string]bool{}
	for _, name := range c.Scanners {
		if scanners[name] {
			return errors.New("扫描器重复")
		}
		scanners[name] = true
		switch name {
		case "issue", "ci", "todo", "duplicate", "missing_test", "fixme", "missing_doc":
		default:
			return fmt.Errorf("unknown scanner %q", name)
		}
	}
	if err := c.validateAgents(); err != nil {
		return err
	}
	if err := c.validateAllowances(); err != nil {
		return err
	}
	if err := c.validateRepoLimits(); err != nil {
		return err
	}
	if err := c.Workflow.validate(); err != nil {
		return err
	}
	if err := c.validateRepoPolicies(); err != nil {
		return err
	}
	for _, r := range c.Repos {
		if err := validateRepoPaths(r); err != nil {
			return fmt.Errorf("%s: %w", r.Name, err)
		}
	}
	if c.Mode == "demo" {
		return nil
	}
	u, err := url.Parse(c.Endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Scheme != "https" && !(u.Scheme == "http" && IsLocal(u.Hostname()))) {
		return errors.New("model_endpoint requires HTTPS or local HTTP")
	}
	if c.Model == "" || c.Label == "" || len(c.Repos) == 0 || c.InputPrice <= 0 || c.OutputPrice <= 0 {
		return errors.New("live mode requires model, issue_label, repositories and positive token prices")
	}
	if exceedsCostCeiling(c.reservation(), c.Budget) {
		return errors.New("daily_usd must cover at least one attempt at configured token prices")
	}
	seen := map[string]bool{}
	for _, r := range c.Repos {
		k := strings.ToLower(r.Name)
		if !forge.ValidTarget(r.Name, r.Base) || seen[k] || len(r.Paths) == 0 {
			return fmt.Errorf("invalid or duplicate repository %q: require base, paths and test settings", r.Name)
		}
		if err := agent.ValidateTest(r.Image, r.Command); err != nil {
			return fmt.Errorf("%s 的测试镜像或命令无效 (%w)", r.Name, err)
		}
		seen[k] = true
	}
	return nil
}
func IsLocal(host string) bool { return host == "localhost" || net.ParseIP(host).IsLoopback() }
func (c Config) repo(name string) (Repo, bool) {
	for _, r := range c.Repos {
		if r.Name == name {
			return r, true
		}
	}
	return Repo{}, false
}
func now() time.Time { return time.Now().UTC() }
