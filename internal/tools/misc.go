package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/kirito/minicode-go/internal/background"
	"github.com/kirito/minicode-go/internal/skills"
	"github.com/kirito/minicode-go/internal/tool"
	"github.com/kirito/minicode-go/internal/workspace"
)

const (
	defaultCommandTimeout = 120 * time.Second
	maxCommandOutputBytes = 1024 * 1024
	defaultWebTimeout     = 12 * time.Second
	defaultWebRetries     = 2
	webUserAgent          = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 MiniCode-Go/0.1"
)

func AskUser() tool.Definition {
	return tool.Definition{
		Name: "ask_user", Description: "Ask the user a clarifying question and stop the current turn until the user replies.",
		InputSchema: tool.ObjectSchema(map[string]any{"question": map[string]any{"type": "string"}}, "question"),
		Run: func(raw json.RawMessage, ctx tool.Context) tool.Result {
			var in struct {
				Question string `json:"question"`
			}
			if err := json.Unmarshal(raw, &in); err != nil || strings.TrimSpace(in.Question) == "" {
				return tool.Result{OK: false, Output: "question is required"}
			}
			return tool.Result{OK: true, Output: strings.TrimSpace(in.Question), AwaitUser: true}
		},
	}
}

func LoadSkill(cwd string) tool.Definition {
	return tool.Definition{
		Name: "load_skill", Description: "Load the full contents of a named SKILL.md file so you can follow that workflow accurately.",
		InputSchema: tool.ObjectSchema(map[string]any{"name": map[string]any{"type": "string"}}, "name"),
		Run: func(raw json.RawMessage, ctx tool.Context) tool.Result {
			var in struct {
				Name string `json:"name"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return fail(err)
			}
			skill, ok := skills.Load(cwd, in.Name)
			if !ok {
				return tool.Result{OK: false, Output: "Unknown skill: " + in.Name}
			}
			return okResult(strings.Join([]string{"SKILL: " + skill.Name, "SOURCE: " + skill.Source, "PATH: " + skill.Path, "", skill.Content}, "\n"))
		},
	}
}

func RunCommand() tool.Definition {
	return tool.Definition{
		Name: "run_command", Description: "Run a common development command from an allowlist. For shell pipelines or variable expansion, pass the full snippet in command and mini-code will run it via bash -lc.",
		InputSchema: tool.ObjectSchema(map[string]any{"command": map[string]any{"type": "string"}, "args": map[string]any{"type": "array"}, "cwd": map[string]any{"type": "string"}}, "command"),
		Run: func(raw json.RawMessage, ctx tool.Context) tool.Result {
			var in struct {
				Command string   `json:"command"`
				Args    []string `json:"args"`
				CWD     string   `json:"cwd"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return fail(err)
			}
			effectiveCWD := ctx.CWD
			if strings.TrimSpace(in.CWD) != "" {
				target, err := workspace.ResolveToolPath(ctx, in.CWD, "list")
				if err != nil {
					return fail(err)
				}
				effectiveCWD = target
			}
			command, args := normalizeCommand(in.Command, in.Args)
			if command == "" {
				return tool.Result{OK: false, Output: "Command not allowed: empty command"}
			}
			useShell := len(in.Args) == 0 && strings.ContainsAny(in.Command, "|&;<>()$`")
			runInBackground := useShell && strings.HasSuffix(strings.TrimSpace(in.Command), "&") && !strings.HasSuffix(strings.TrimSpace(in.Command), "&&")
			known := allowedCommand(command)
			force := ""
			if !useShell && !known {
				force = fmt.Sprintf("Unknown command '%s' is not in the built-in read-only/development set", command)
			}
			actualCmd, actualArgs := command, args
			if useShell {
				actualCmd = "bash"
				snippet := strings.TrimSpace(in.Command)
				if runInBackground {
					snippet = strings.TrimSpace(strings.TrimSuffix(snippet, "&"))
				}
				actualArgs = []string{"-lc", snippet}
			}
			if ctx.Permission != nil {
				if force != "" {
					if err := ctx.Permission.EnsureCommand(actualCmd, actualArgs, effectiveCWD, force); err != nil {
						return fail(err)
					}
				} else if useShell || !readOnlyCommand(command) {
					if err := ctx.Permission.EnsureCommand(actualCmd, actualArgs, effectiveCWD, ""); err != nil {
						return fail(err)
					}
				}
			}
			if runInBackground {
				cmd := exec.Command(actualCmd, actualArgs...)
				cmd.Dir = effectiveCWD
				cmd.Env = os.Environ()
				cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
				if err := cmd.Start(); err != nil {
					return fail(err)
				}
				task := background.Register(strings.TrimSpace(strings.TrimSuffix(in.Command, "&")), cmd.Process.Pid, effectiveCWD)
				return tool.Result{OK: true, Output: fmt.Sprintf("Background command started.\nTASK: %s\nPID: %d", task.TaskID, task.PID), BackgroundTask: task}
			}
			ctxRun := context.Background()
			timeout := commandTimeout()
			var cancel context.CancelFunc
			if timeout > 0 {
				ctxRun, cancel = context.WithTimeout(ctxRun, timeout)
				defer cancel()
			}
			cmd := exec.CommandContext(ctxRun, actualCmd, actualArgs...)
			cmd.Dir = effectiveCWD
			cmd.Env = os.Environ()
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			var out limitedBuffer
			cmd.Stdout = &out
			cmd.Stderr = &out
			err := cmd.Run()
			text := strings.TrimSpace(out.String())
			if ctxRun.Err() == context.DeadlineExceeded {
				if cmd.Process != nil {
					_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
				}
				return tool.Result{OK: false, Output: strings.TrimSpace(text + "\nCommand timed out after " + timeout.String())}
			}
			if out.Truncated() {
				text = strings.TrimSpace(text + "\n\n[Output truncated after 1MB]")
			}
			if err != nil {
				return tool.Result{OK: false, Output: strings.TrimSpace(text + "\n" + err.Error())}
			}
			return tool.Result{OK: true, Output: text}
		},
	}
}

type limitedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.limit <= 0 {
		b.limit = maxCommandOutputBytes
	}
	remaining := b.limit - b.buf.Len()
	if remaining <= 0 {
		b.truncated = true
		return len(p), nil
	}
	if len(p) > remaining {
		_, _ = b.buf.Write(p[:remaining])
		b.truncated = true
		return len(p), nil
	}
	_, _ = b.buf.Write(p)
	return len(p), nil
}

func (b *limitedBuffer) String() string { return b.buf.String() }
func (b *limitedBuffer) Truncated() bool {
	return b.truncated
}

func commandTimeout() time.Duration {
	raw := strings.TrimSpace(os.Getenv("MINI_CODE_COMMAND_TIMEOUT_MS"))
	if raw == "" {
		return defaultCommandTimeout
	}
	ms, err := strconv.Atoi(raw)
	if err != nil || ms < 0 {
		return defaultCommandTimeout
	}
	if ms == 0 {
		return 0
	}
	return time.Duration(ms) * time.Millisecond
}

func WebFetch() tool.Definition {
	return tool.Definition{
		Name: "web_fetch", Description: "Fetch a web page and extract its readable text content. Use this after web_search when you need the full content of a specific page.",
		InputSchema: tool.ObjectSchema(map[string]any{"url": map[string]any{"type": "string"}, "max_chars": map[string]any{"type": "number"}}, "url"),
		Run: func(raw json.RawMessage, ctx tool.Context) tool.Result {
			var in struct {
				URL      string `json:"url"`
				MaxChars int    `json:"max_chars"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return fail(err)
			}
			if in.MaxChars <= 0 {
				in.MaxChars = 12000
			}
			resp, err := fetchWithRetry(in.URL, map[string]string{
				"user-agent":      webUserAgent,
				"accept":          "text/html,application/xhtml+xml,application/xml;q=0.9,text/plain;q=0.8,*/*;q=0.7",
				"accept-language": "en-US,en;q=0.9",
			}, defaultWebTimeout, defaultWebRetries)
			if err != nil {
				return tool.Result{OK: false, Output: "Web fetch failed: " + err.Error()}
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(io.LimitReader(resp.Body, int64(in.MaxChars*2)))
			text := string(body)
			contentType := resp.Header.Get("content-type")
			finalURL := resp.Request.URL.String()
			if strings.Contains(strings.ToLower(contentType), "html") {
				if redirect := extractHTMLRedirectURL(text, finalURL); redirect != "" && redirect != finalURL {
					resp.Body.Close()
					resp, err = fetchWithRetry(redirect, map[string]string{
						"user-agent":      webUserAgent,
						"accept":          "text/html,application/xhtml+xml,application/xml;q=0.9,text/plain;q=0.8,*/*;q=0.7",
						"accept-language": "en-US,en;q=0.9",
					}, defaultWebTimeout, defaultWebRetries)
					if err != nil {
						return tool.Result{OK: false, Output: "Web fetch failed: " + err.Error()}
					}
					defer resp.Body.Close()
					body, _ = io.ReadAll(io.LimitReader(resp.Body, int64(in.MaxChars*2)))
					text = string(body)
					contentType = resp.Header.Get("content-type")
					finalURL = resp.Request.URL.String()
				}
			}
			content := text
			title := ""
			if strings.Contains(strings.ToLower(contentType), "html") {
				title = extractTitle(text)
				content = extractReadableText(text)
			}
			if len(content) > in.MaxChars {
				content = content[:in.MaxChars]
			}
			lines := []string{"URL: " + in.URL, "FINAL_URL: " + finalURL, fmt.Sprintf("STATUS: %d %s", resp.StatusCode, resp.Status), "CONTENT_TYPE: " + contentType}
			if title != "" {
				lines = append(lines, "TITLE: "+title)
			}
			lines = append(lines, "", strings.TrimSpace(content))
			if resp.StatusCode >= 400 {
				return tool.Result{OK: false, Output: strings.Join(lines[:4], "\n")}
			}
			return tool.Result{OK: true, Output: strings.Join(lines, "\n")}
		},
	}
}

func WebSearch() tool.Definition {
	return tool.Definition{
		Name: "web_search", Description: "Search the public web using DuckDuckGo. Use this for current information, documentation, or anything outside the local workspace.",
		InputSchema: tool.ObjectSchema(map[string]any{"query": map[string]any{"type": "string"}, "max_results": map[string]any{"type": "number"}, "allowed_domains": map[string]any{"type": "array"}, "blocked_domains": map[string]any{"type": "array"}}, "query"),
		Run: func(raw json.RawMessage, ctx tool.Context) tool.Result {
			var in struct {
				Query          string   `json:"query"`
				MaxResults     int      `json:"max_results"`
				AllowedDomains []string `json:"allowed_domains"`
				BlockedDomains []string `json:"blocked_domains"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return fail(err)
			}
			if in.MaxResults <= 0 {
				in.MaxResults = 5
			}
			results, err := searchWeb(in.Query, in.MaxResults, in.AllowedDomains, in.BlockedDomains)
			if err != nil {
				return tool.Result{OK: false, Output: "Web search failed: " + err.Error()}
			}
			if len(results) == 0 {
				return tool.Result{OK: true, Output: "No results found."}
			}
			lines := []string{"QUERY: " + in.Query, ""}
			for i, r := range results {
				lines = append(lines, fmt.Sprintf("[%d] %s", i+1, r.title))
				lines = append(lines, "    URL: "+r.link)
				if r.display != "" {
					lines = append(lines, "    DISPLAY: "+r.display)
				}
				if r.snippet != "" {
					lines = append(lines, "    "+r.snippet)
				}
				lines = append(lines, "")
			}
			return tool.Result{OK: true, Output: strings.Join(lines, "\n")}
		},
	}
}

type webResult struct{ title, link, snippet, display string }

func searchWeb(query string, max int, allowed, blocked []string) ([]webResult, error) {
	type provider struct{ name, endpoint, lang string }
	providers := []provider{
		{"duckduckgo-lite", "https://lite.duckduckgo.com/lite/?q=" + url.QueryEscape(query), "en-US,en;q=0.9"},
		{"sogou", "https://www.sogou.com/web?query=" + url.QueryEscape(query), "zh-CN,zh;q=0.9,en;q=0.6"},
	}
	var errs []string
	for _, p := range providers {
		resp, err := fetchWithRetry(p.endpoint, map[string]string{
			"user-agent":      webUserAgent,
			"accept":          "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
			"accept-language": p.lang,
		}, defaultWebTimeout, defaultWebRetries)
		if err != nil {
			errs = append(errs, p.name+": "+err.Error())
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
		_ = resp.Body.Close()
		if resp.StatusCode >= 400 {
			errs = append(errs, p.name+": "+resp.Status)
			continue
		}
		results := parseSearchHTMLProvider(p.name, string(body))
		results = filterDomains(results, allowed, blocked)
		if len(results) > max {
			results = results[:max]
		}
		if len(results) > 0 {
			return results, nil
		}
	}
	return nil, fmt.Errorf("all search providers failed (%s)", strings.Join(errs, "; "))
}

func parseSearchHTML(html string) []webResult {
	results := parseSearchHTMLProvider("duckduckgo-lite", html)
	if len(results) > 0 {
		return results
	}
	return parseSearchHTMLProvider("sogou", html)
}

func parseSearchHTMLProvider(provider, html string) []webResult {
	if provider == "duckduckgo-lite" {
		if results := parseDuckDuckGoLite(html); len(results) > 0 {
			return results
		}
	}
	if provider == "sogou" {
		if results := parseSogou(html); len(results) > 0 {
			return results
		}
	}
	var out []webResult
	anchorRe := regexp.MustCompile(`(?is)<a\b[^>]*href\s*=\s*["']([^"']+)["'][^>]*>(.*?)</a>`)
	for _, m := range anchorRe.FindAllStringSubmatch(html, -1) {
		href := decodeHTML(m[1])
		title := strings.TrimSpace(stripHTML(m[2]))
		if title == "" || href == "" || strings.Contains(strings.ToLower(title), "feedback") {
			continue
		}
		link := normalizeSearchLink(href)
		if !strings.HasPrefix(link, "http") {
			continue
		}
		out = append(out, webResult{title: title, link: link, snippet: ""})
		if len(out) >= 20 {
			break
		}
	}
	return out
}

func parseDuckDuckGoLite(html string) []webResult {
	anchorRe := regexp.MustCompile(`(?is)<a\b[^>]*class\s*=\s*["'][^"']*\bresult-link\b[^"']*["'][^>]*>.*?</a>`)
	matches := anchorRe.FindAllStringIndex(html, -1)
	var out []webResult
	for i, loc := range matches {
		anchor := html[loc[0]:loc[1]]
		rawHref := firstMatch(`(?is)href\s*=\s*["']([^"']+)["']`, anchor, 1)
		title := strings.TrimSpace(decodeHTML(stripHTML(anchor)))
		nextStart := len(html)
		if i+1 < len(matches) {
			nextStart = matches[i+1][0]
		}
		block := html[loc[0]:nextStart]
		snippet := strings.TrimSpace(decodeHTML(stripHTML(firstMatch(`(?is)<td[^>]*class\s*=\s*["'][^"']*\bresult-snippet\b[^"']*["'][^>]*>(.*?)</td>`, block, 1))))
		display := strings.TrimSpace(decodeHTML(stripHTML(firstMatch(`(?is)<span[^>]*class\s*=\s*["'][^"']*\blink-text\b[^"']*["'][^>]*>(.*?)</span>`, block, 1))))
		link := normalizeSearchLink(rawHref)
		if title != "" && link != "" && strings.HasPrefix(link, "http") {
			out = append(out, webResult{title: title, link: link, snippet: snippet, display: display})
		}
	}
	return out
}

func parseSogou(html string) []webResult {
	h3Re := regexp.MustCompile(`(?is)<h3\b[^>]*>.*?</h3>`)
	matches := h3Re.FindAllStringIndex(html, -1)
	var out []webResult
	for i, loc := range matches {
		h3 := html[loc[0]:loc[1]]
		rawHref := firstMatch(`(?is)href\s*=\s*["']([^"']+)["']`, h3, 1)
		title := strings.TrimSpace(decodeHTML(stripHTML(firstMatch(`(?is)<a\b[^>]*>(.*?)</a>`, h3, 1))))
		link := normalizeSearchLink(rawHref)
		if title == "" || link == "" {
			continue
		}
		nextStart := len(html)
		if i+1 < len(matches) {
			nextStart = matches[i+1][0]
		}
		block := html[loc[0]:nextStart]
		snippet := strings.TrimSpace(decodeHTML(stripHTML(firstMatch(`(?is)<(?:div|p)\b[^>]*class\s*=\s*["'][^"']*(?:fz-mid|str-text-info|text-layout|space-txt)[^"']*["'][^>]*>(.*?)</(?:div|p)>`, block, 1))))
		display := link
		if u, err := url.Parse(link); err == nil {
			display = u.Hostname()
		}
		out = append(out, webResult{title: title, link: link, snippet: snippet, display: display})
	}
	return out
}

func normalizeSearchLink(href string) string {
	href = strings.TrimSpace(decodeHTML(href))
	if strings.HasPrefix(href, "//") {
		href = "https:" + href
	}
	u, err := url.Parse(href)
	if err == nil {
		if uddg := u.Query().Get("uddg"); uddg != "" {
			if decoded, err := url.QueryUnescape(uddg); err == nil {
				return decoded
			}
		}
		if u.IsAbs() {
			return u.String()
		}
	}
	if strings.HasPrefix(href, "/") {
		return "https://www.sogou.com" + href
	}
	return href
}

func fetchWithRetry(endpoint string, headers map[string]string, timeout time.Duration, retries int) (*http.Response, error) {
	var lastErr error
	var lastResp *http.Response
	for attempt := 0; attempt <= retries; attempt++ {
		// 每次重试都创建新的 request/context，避免复用已取消的请求。
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			cancel()
			return nil, err
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		cancel()
		if err != nil {
			lastErr = fmt.Errorf("request failed for %s: %w", endpoint, err)
			if attempt < retries {
				time.Sleep(time.Duration(300*(1<<attempt)) * time.Millisecond)
				continue
			}
			return nil, lastErr
		}
		lastResp = resp
		if (resp.StatusCode == 429 || resp.StatusCode >= 500) && attempt < retries {
			_ = resp.Body.Close()
			time.Sleep(time.Duration(300*(1<<attempt)) * time.Millisecond)
			continue
		}
		return resp, nil
	}
	if lastResp != nil {
		return lastResp, nil
	}
	return nil, lastErr
}

func firstMatch(pattern, text string, group int) string {
	re := regexp.MustCompile(pattern)
	m := re.FindStringSubmatch(text)
	if len(m) > group {
		return m[group]
	}
	return ""
}

func extractHTMLRedirectURL(html, baseURL string) string {
	raw := firstMatch(`(?is)window\.location(?:\.href)?(?:\.replace)?\(["'](.*?)["']\)`, html, 1)
	if raw == "" {
		raw = firstMatch(`(?is)window\.location(?:\.href)?\s*=\s*["'](.*?)["']`, html, 1)
	}
	if raw == "" {
		raw = firstMatch(`(?is)<meta[^>]*http-equiv=["']refresh["'][^>]*content=["'][^"']*url\s*=\s*([^"'>;]+)[^"']*["'][^>]*>`, html, 1)
	}
	if raw == "" {
		raw = firstMatch(`(?is)<meta[^>]*content=["'][^"']*url\s*=\s*([^"'>;]+)[^"']*["'][^>]*http-equiv=["']refresh["'][^>]*>`, html, 1)
	}
	raw = strings.TrimSpace(decodeHTML(raw))
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	base, err := url.Parse(baseURL)
	if err != nil {
		return u.String()
	}
	return base.ResolveReference(u).String()
}

func extractTitle(html string) string {
	return strings.TrimSpace(decodeHTML(stripHTML(firstMatch(`(?is)<title[^>]*>(.*?)</title>`, html, 1))))
}

func extractReadableText(html string) string {
	replacements := []string{
		`(?is)<script[\s\S]*?</script>`,
		`(?is)<style[\s\S]*?</style>`,
		`(?is)<noscript[\s\S]*?</noscript>`,
		`(?is)<svg[\s\S]*?</svg>`,
	}
	out := html
	for _, pattern := range replacements {
		out = regexp.MustCompile(pattern).ReplaceAllString(out, " ")
	}
	return strings.TrimSpace(decodeHTML(stripHTML(out)))
}

func filterDomains(results []webResult, allowed, blocked []string) []webResult {
	allowed = normalizeDomains(allowed)
	blocked = normalizeDomains(blocked)
	var out []webResult
	for _, r := range results {
		u, err := url.Parse(r.link)
		if err != nil {
			continue
		}
		host := strings.ToLower(u.Hostname())
		if domainMatchAny(host, blocked) {
			continue
		}
		if len(allowed) > 0 && !domainMatchAny(host, allowed) {
			continue
		}
		out = append(out, r)
	}
	return out
}

func normalizeDomains(domains []string) []string {
	var out []string
	for _, d := range domains {
		d = strings.TrimPrefix(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(d)), "*."), ".")
		if d != "" {
			out = append(out, d)
		}
	}
	return out
}

func domainMatchAny(host string, domains []string) bool {
	for _, d := range domains {
		if host == d || strings.HasSuffix(host, "."+d) {
			return true
		}
	}
	return false
}

func normalizeCommand(commandLine string, args []string) (string, []string) {
	if len(args) > 0 {
		return strings.TrimSpace(commandLine), args
	}
	parts := splitCommandLine(strings.TrimSpace(commandLine))
	if len(parts) == 0 {
		return "", nil
	}
	return parts[0], parts[1:]
}

func splitCommandLine(s string) []string {
	var parts []string
	var cur strings.Builder
	var quote rune
	escaping := false
	for _, r := range s {
		if escaping {
			cur.WriteRune(r)
			escaping = false
			continue
		}
		if r == '\\' {
			escaping = true
			continue
		}
		if quote != 0 {
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
			continue
		}
		if r == '\'' || r == '"' {
			quote = r
			continue
		}
		if r == ' ' || r == '\t' || r == '\n' {
			if cur.Len() > 0 {
				parts = append(parts, cur.String())
				cur.Reset()
			}
			continue
		}
		cur.WriteRune(r)
	}
	if cur.Len() > 0 {
		parts = append(parts, cur.String())
	}
	return parts
}

func allowedCommand(c string) bool {
	return readOnlyCommand(c) || map[string]bool{"git": true, "npm": true, "node": true, "python3": true, "pytest": true, "bash": true, "sh": true, "bun": true, "go": true}[c]
}
func readOnlyCommand(c string) bool {
	return map[string]bool{"pwd": true, "ls": true, "find": true, "rg": true, "grep": true, "cat": true, "head": true, "tail": true, "wc": true, "sed": true, "echo": true, "df": true, "du": true, "free": true, "uname": true, "uptime": true, "whoami": true}[c]
}

func stripHTML(s string) string {
	var out strings.Builder
	inTag := false
	for _, r := range s {
		switch r {
		case '<':
			inTag = true
		case '>':
			inTag = false
			out.WriteRune(' ')
		default:
			if !inTag {
				out.WriteRune(r)
			}
		}
	}
	return strings.Join(strings.Fields(out.String()), " ")
}

func decodeHTML(value string) string {
	replacer := strings.NewReplacer(
		"&amp;", "&",
		"&quot;", "\"",
		"&#x27;", "'",
		"&#39;", "'",
		"&lt;", "<",
		"&gt;", ">",
		"&#x2F;", "/",
		"&#47;", "/",
		"&nbsp;", " ",
	)
	return replacer.Replace(value)
}

func okResult(output string) tool.Result { return tool.Result{OK: true, Output: output} }
