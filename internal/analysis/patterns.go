// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package analysis

import (
	"bytes"
	"regexp"
	"strings"
)

// The markers of known attacks. The list is our own and small on purpose:
// each pattern marks the bytes it found, so that an analyst sees why, and
// none of them decides anything. They are hints, not a firewall. Every
// pattern is RE2 and runs in linear time on any input.

// detector finds the matches of one kind of attack in bytes.
type detector struct {
	code string
	find func(b []byte, emit func(start, end int, variant string))
}

// regexDetector reports every match of the patterns.
func regexDetector(code string, patterns ...string) detector {
	res := make([]*regexp.Regexp, len(patterns))
	for i, p := range patterns {
		res[i] = regexp.MustCompile(p)
	}
	return detector{code: code, find: func(b []byte, emit func(int, int, string)) {
		for _, re := range res {
			eachMatch(re, b, func(s, e int) { emit(s, e, "") })
		}
	}}
}

// eachMatch calls fn for every match of re in b, without holding them all.
func eachMatch(re *regexp.Regexp, b []byte, fn func(start, end int)) {
	for pos := 0; pos <= len(b); {
		loc := re.FindIndex(b[pos:])
		if loc == nil {
			return
		}
		s, e := pos+loc[0], pos+loc[1]
		fn(s, e)
		if e > s {
			pos = e
		} else {
			pos = e + 1
		}
	}
}

// An escaped slash or backslash, and an escaped dot, as attackers write
// them to get past filters: percent-encoded, double-encoded and as the
// overlong UTF-8 forms that old decoders accepted.
const (
	dot   = `(?:\.|%2e|%252e|%c0%ae|%e0%80%ae)`
	slash = `(?:/|\\|%2f|%5c|%252f|%255c|%c0%af|%c1%9c)`
)

var (
	traversal = regexDetector(CodePathTraversal, `(?i)`+dot+dot+slash)

	// A path that ends in "..", which only shows in the path on its own.
	traversalAtEnd = regexDetector(CodePathTraversal, `(?i)`+slash+dot+dot+`$`)

	sqlInjection = regexDetector(CodeSQLInjection,
		`(?i)\bunion(?:\s|\+|/\*[^*]{0,64}\*/)+(?:all(?:\s|\+|/\*[^*]{0,64}\*/)+)?select\b`,
		`(?i)['"\x60]\s*\)?\s*(?:or|and|\|\||&&)\s*\(?\s*['"]?\w+['"]?\s*(?:=|<|>|\blike\b|\bis\b)`,
		`(?i)\b(?:sleep|benchmark|pg_sleep|extractvalue|updatexml|load_file|dbms_pipe\.receive_message)\s*\(`,
		`(?i)\bwaitfor\s+delay\b`,
		`(?i)\binformation_schema\b`,
		`(?i)['"]\s*\)?\s*(?:--(?:[\s+]|$)|/\*)`,
		`(?i);\s*(?:drop|truncate|shutdown|exec|xp_cmdshell)\b`,
	)

	xss = regexDetector(CodeXSS,
		`(?i)<\s*(?:script|iframe|object|embed|svg|math|base)\b`,
		`(?i)\bjavascript\s*:`,
		`(?i)\bon(?:error|load|mouseover|focus|focusin|click|toggle|begin|animationstart|pointerover)\s*=`,
		`(?i)\bdocument\s*\.\s*(?:cookie|domain|location)\b`,
		`(?i)\b(?:alert|prompt|confirm)\s*[(\x60]\s*(?:\d|['"\x60]|document)`,
	)

	template = regexDetector(CodeTemplate,
		`\{\{[^{}]{0,64}\}\}`,
		`\{%[^%]{0,64}%\}`,
		`<%=?[^%]{0,64}%>`,
		`#\{[^{}]{0,64}\}`,
		`\$\{[^{}]{0,64}\}`,
	)

	shell = regexDetector(CodeShell,
		`(?i)(?:[;|]|&&|\$\(|\x60)\s*(?:id|whoami|uname|cat|wget|curl|nc|ncat|bash|sh|ping|nslookup|powershell|cmd(?:\.exe)?|echo|busybox|chmod|rm)(?:\s|$|[;&|<>\x60)])`,
		`(?i)/bin/(?:ba|z|da|k)?sh\b`,
		// Shellshock: a function definition in a value that bash imports.
		`\(\)\s*\{\s*:\s*;\s*\}\s*;`,
	)

	crlf = regexDetector(CodeCRLF,
		`(?i)%(?:25)*0[da]`,
		// U+560A and U+560D, which some servers cut to LF and CR.
		`(?i)%e5%98%8[ad]`,
	)

	probePath = regexDetector(CodeProbePath,
		`(?i)/(?:\.env\b|\.git(?:/|$)|\.svn/|\.hg/|\.ds_store|\.aws/|\.ssh/|\.htpasswd|\.htaccess|\.vscode/|wp-login\.php|wp-admin\b|xmlrpc\.php|phpmyadmin|etc/passwd|etc/shadow|proc/self/|server-status|actuator(?:/|$)|cgi-bin/|vendor/phpunit|boaform|hnap1|web\.config)`,
	)

	oast = detector{code: CodeOASTDomain, find: findOAST}

	log4shell = detector{code: CodeLog4Shell, find: findLog4Shell}
)

// Detectors by scope. Log4Shell runs before the template markers, which
// skip what it found: a lookup is the more precise finding.
var (
	commonDetectors = []detector{traversal, sqlInjection, xss, log4shell, template, shell, oast}
	headDetectors   = append(append([]detector{}, commonDetectors...), crlf)
	// pathOnly run on the path of the target alone.
	pathOnly = []detector{probePath, traversalAtEnd}
)

// Domains of out-of-band testing services: a payload that names one asks
// the target to call back, which proves that it ran. They are found by
// their fixed endings and widened to the host name before them; a pattern
// with a bounded repeat before the ending would try that repeat at every
// byte.
var oastDomains = []struct{ suffix, variant string }{
	{".oastify.com", "burp_collaborator"},
	{".burpcollaborator.net", "burp_collaborator"},
	{".interact.sh", "interactsh"},
	{".interactsh.com", "interactsh"},
	{".oast.pro", "interactsh"},
	{".oast.live", "interactsh"},
	{".oast.site", "interactsh"},
	{".oast.online", "interactsh"},
	{".oast.fun", "interactsh"},
	{".oast.me", "interactsh"},
	{".dnslog.cn", "dnslog"},
	{".canarytokens.com", "canarytokens"},
}

// maxHostPrefix bounds the host name before the ending of a domain.
const maxHostPrefix = 200

func findOAST(b []byte, emit func(int, int, string)) {
	l := lowerASCII(b)
	for _, d := range oastDomains {
		for pos := 0; pos < len(l); {
			i := bytes.Index(l[pos:], []byte(d.suffix))
			if i < 0 {
				break
			}
			i += pos
			end := i + len(d.suffix)
			pos = end
			// The name must end here; a dot may close it as a fully
			// qualified name, but not go on to a longer one.
			next := end
			if next < len(l) && l[next] == '.' {
				next++
			}
			if next < len(l) && hostByte(l[next]) {
				continue
			}
			start := i
			for start > 0 && i-start < maxHostPrefix && hostByte(l[start-1]) {
				start--
			}
			if start < i {
				emit(start, end, d.variant)
			}
		}
	}
}

func hostByte(ch byte) bool {
	return 'a' <= ch && ch <= 'z' || '0' <= ch && ch <= '9' || ch == '-' || ch == '.' || ch == '_'
}

// Log4Shell: a Log4j lookup such as ${jndi:ldap://…}, also when it is
// spelled with nested lookups that Log4j resolves first, such as
// ${${lower:j}ndi:…} or ${${::-j}${::-n}di:…}.
const (
	// maxLookup bounds the bytes of one lookup expression.
	maxLookup = 512
	// maxReductions bounds how many nested lookups are resolved in one.
	maxReductions = 32
)

// log4jLookups are prefixes of Log4j lookups. A lookup other than jndi
// reads data or hides a jndi lookup; seen in a request, it is a probe.
var log4jLookups = []string{
	"jndi:", "env:", "sys:", "java:", "ctx:", "main:", "bundle:", "docker:", "k8s:", "spring:",
	"log4j:", "web:", "marker:", "event:", "base64:", "lower:", "upper:", "date:", "::-",
}

func findLog4Shell(b []byte, emit func(int, int, string)) {
	for pos := 0; pos < len(b); {
		i := bytes.Index(b[pos:], []byte("${"))
		if i < 0 {
			return
		}
		s := pos + i
		expr := b[s:min(len(b), s+maxLookup)]
		expr = expr[:closing(expr)]
		variant := ""
		switch {
		case hidesJNDI(expr):
			variant = "jndi"
		case hasLookupPrefix(expr[2:]):
			variant = "lookup"
		}
		if variant != "" {
			emit(s, s+len(expr), variant)
		}
		// The nested lookups of an expression belong to it, so the search
		// goes on after it; this keeps the work linear.
		pos = s + max(len(expr), 2)
	}
}

// closing returns the length of the expression that starts with "${" at
// the start of b: up to its matching brace, or all of b.
func closing(b []byte) int {
	depth := 0
	for i := 0; i < len(b); i++ {
		switch {
		case b[i] == '$' && i+1 < len(b) && b[i+1] == '{':
			depth++
			i++
		case b[i] == '}':
			depth--
			if depth == 0 {
				return i + 1
			}
		}
	}
	return len(b)
}

func hasLookupPrefix(b []byte) bool {
	l := lowerASCII(b[:min(len(b), 16)])
	for _, p := range log4jLookups {
		if bytes.HasPrefix(l, []byte(p)) {
			return true
		}
	}
	return false
}

// hidesJNDI resolves the nested lookups that only rewrite text (lower,
// upper, date, and any lookup with a default value, such as ${::-j} or
// ${env:X:-j}), innermost first, and reports whether a jndi lookup is left.
func hidesJNDI(expr []byte) bool {
	s := string(lowerASCII(expr))
	for range maxReductions {
		if strings.Contains(s, "${jndi:") {
			return true
		}
		end := strings.IndexByte(s, '}')
		if end < 0 {
			return false
		}
		open := strings.LastIndex(s[:end], "${")
		if open < 0 {
			// A brace without a lookup before it: nothing before it can
			// take part in one any more.
			s = s[end+1:]
			continue
		}
		s = s[:open] + resolve(s[open+2:end]) + s[end+1:]
	}
	return strings.Contains(s, "${jndi:")
}

// resolve gives the text a lookup stands for, when that follows from the
// lookup itself. Anything else becomes a NUL, so that it cannot join the
// text around it into a lookup.
func resolve(content string) string {
	if i := strings.Index(content, ":-"); i >= 0 {
		return content[i+2:]
	}
	for _, p := range []string{"lower:", "upper:"} {
		if v, ok := strings.CutPrefix(content, p); ok {
			return v
		}
	}
	if v, ok := strings.CutPrefix(content, "date:"); ok {
		return strings.Trim(v, "'")
	}
	return "\x00"
}

// Scanners that name themselves in the User-Agent field, by the text they
// send and the name the finding gives them.
var scanners = []struct{ needle, name string }{
	{"sqlmap", "sqlmap"},
	{"nikto", "nikto"},
	{"nmap", "nmap"},
	{"masscan", "masscan"},
	{"zgrab", "zgrab"},
	{"nuclei", "nuclei"},
	{"gobuster", "gobuster"},
	{"dirbuster", "dirbuster"},
	{"fuzz faster u fool", "ffuf"},
	{"ffuf", "ffuf"},
	{"wpscan", "wpscan"},
	{"acunetix", "acunetix"},
	{"nessus", "nessus"},
	{"openvas", "openvas"},
	{"hydra", "hydra"},
}

// scannerIn finds the first scanner named in a User-Agent value.
func scannerIn(value []byte) (start, end int, name string, ok bool) {
	l := lowerASCII(value)
	best := -1
	for _, s := range scanners {
		if i := bytes.Index(l, []byte(s.needle)); i >= 0 && (best < 0 || i < best) {
			best, end, name = i, i+len(s.needle), s.name
		}
	}
	return best, end, name, best >= 0
}

// lowerASCII returns a copy of b with ASCII letters in lower case and every
// other byte unchanged, so that offsets stay the same.
func lowerASCII(b []byte) []byte {
	out := make([]byte, len(b))
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		out[i] = c
	}
	return out
}
