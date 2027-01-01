package service

import (
	"regexp"
	"strings"
)

var (
	secretAssignment = regexp.MustCompile(`(?i)["']?\b(api[_-]?key|x-api-key|access[_-]?token|refresh[_-]?token|client[_-]?secret|secret|password|passwd|authorization|cookie|token)\b["']?\s*[:=]\s*(?:"[^"\n]*"|'[^'\n]*'|[^\s,;}]+)`)
	bearerToken      = regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/-]{12,}`)
	commonSecret     = regexp.MustCompile(`(sk-[A-Za-z0-9._-]{16,}|ghp_[A-Za-z0-9]{20,}|xox[baprs]-[A-Za-z0-9-]{10,}|AKIA[0-9A-Z]{16}|-----BEGIN [A-Z ]*PRIVATE KEY-----)`)
)

type secretSpan struct {
	start int
	end   int
}

// secretValueSpans returns byte ranges of credential key/value assignments.
// It intentionally covers quoted JSON-style keys and values so that tool
// output such as {"api_key":"..."} is caught, not only shell-style key=value.
func secretValueSpans(line string) []secretSpan {
	matches := secretAssignment.FindAllStringIndex(line, -1)
	if len(matches) == 0 {
		return nil
	}
	spans := make([]secretSpan, 0, len(matches))
	for _, m := range matches {
		spans = append(spans, secretSpan{start: m[0], end: m[1]})
	}
	return spans
}

// redactSecretSpans replaces only the matched assignments while retaining
// unrelated fields on the same JSON line. If a line cannot be safely parsed
// by the conservative regex, the caller still sees each explicit value gone.
func redactSecretSpans(line string, spans []secretSpan) string {
	if len(spans) == 0 {
		return line
	}
	var b strings.Builder
	cursor := 0
	for _, sp := range spans {
		if sp.start < cursor {
			continue
		}
		b.WriteString(line[cursor:sp.start])
		b.WriteString("[凭据内容已过滤]")
		cursor = sp.end
	}
	if cursor < len(line) {
		b.WriteString(line[cursor:])
	}
	return b.String()
}

// ContainsLikelySecret reports whether text contains obvious credential
// material that should not be written to the knowledge base.
func ContainsLikelySecret(text string) bool {
	if text == "" {
		return false
	}
	if commonSecret.MatchString(text) || bearerToken.MatchString(text) {
		return true
	}
	for _, line := range strings.Split(text, "\n") {
		if secretAssignment.MatchString(line) {
			return true
		}
	}
	return false
}

// SanitizeEvidence removes common credential assignments before evidence is
// stored. It is intentionally conservative: a redacted value is preferable
// to leaking a credential into a long-lived snapshot.
func SanitizeEvidence(text string) string {
	return sanitizeEvidence(text)
}

func sanitizeEvidence(text string) string {
	if text == "" {
		return ""
	}
	lines := strings.Split(text, "\n")
	inPrivateKey := false
	for i, line := range lines {
		trim := strings.TrimSpace(line)
		upper := strings.ToUpper(trim)
		if strings.HasPrefix(upper, "-----BEGIN ") && strings.Contains(upper, "PRIVATE KEY-----") {
			inPrivateKey = true
			lines[i] = "[凭据内容已过滤]"
			continue
		}
		if inPrivateKey {
			lines[i] = "[凭据内容已过滤]"
			if strings.HasPrefix(upper, "-----END ") {
				inPrivateKey = false
			}
			continue
		}
		if spans := secretValueSpans(line); len(spans) > 0 {
			lines[i] = redactSecretSpans(line, spans)
		}
		if bearerToken.MatchString(line) {
			lines[i] = "[凭据内容已过滤]"
		}
	}
	return strings.Join(lines, "\n")
}

var explicitPurgePhrases = []string{
	"彻底删除", "永久删除", "彻底清除", "永久清除", "不可恢复", "无法恢复", "不可逆",
	"彻底删掉", "永久删掉",
	"permanently delete", "delete permanently", "permanent deletion",
	"irreversible", "unrecoverable",
}

// HasExplicitPurgeIntent reports whether a user's original words explicitly
// request irreversible deletion rather than ordinary soft deletion. This is a
// server-side guard against an Agent or prompt-injected source history
// inventing a permanent-purge request.
func HasExplicitPurgeIntent(text string) bool {
	lower := strings.ToLower(strings.TrimSpace(text))
	if lower == "" {
		return false
	}
	for _, phrase := range explicitPurgePhrases {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	return false
}
