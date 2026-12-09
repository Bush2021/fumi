package app

import (
	"regexp"
	"strings"
)

// codeWords are what mail carrying a sign-in code says of it.
var codeWords = []string{"code", "otp", "passcode", "pin", "验证码", "校验码", "动态码", "确认码", "认证码", "安全码", "登录码", "コード", "인증"}

// codeDigits are the numbers that can be a code: four to eight digits,
// maybe split once by a space or a dash, as "482 913".
var codeDigits = regexp.MustCompile(`(?:^|[^\p{L}\p{N}.,:/#+$€£¥￥-])(\d{3,4}[ -]\d{3,4}|\d{4,8})(?:$|[^\p{L}\p{N}%.,/:-]|[.,:](?:\s|$))`)

// signInCode returns the sign-in code a message's subject or the start of
// its text gives, as Flectar's and iOS's autofill find it: a number of
// four to eight digits in mail that names a code. Numbers that look like
// years are left out.
func signInCode(subject, snippet string) string {
	text := subject + "\n" + snippet
	lower := strings.ToLower(text)
	named := false
	for _, w := range codeWords {
		if i := strings.Index(lower, w); i >= 0 && wordAt(lower, i, len(w)) {
			named = true
			break
		}
	}
	if !named {
		return ""
	}
	for _, m := range codeDigits.FindAllStringSubmatch(text, -1) {
		code := strings.NewReplacer(" ", "", "-", "").Replace(m[1])
		if len(code) < 4 || len(code) > 8 {
			continue
		}
		if len(code) == 4 && (strings.HasPrefix(code, "19") || strings.HasPrefix(code, "20")) {
			continue
		}
		return code
	}
	return ""
}

// wordAt tells whether the word found at i of text stands alone: Latin
// words need no letter around them, as "code" in "encoded" has.
func wordAt(text string, i, n int) bool {
	isLatin := func(b byte) bool { return b >= 'a' && b <= 'z' }
	if !isLatin(text[i]) {
		return true
	}
	return (i == 0 || !isLatin(text[i-1])) && (i+n >= len(text) || !isLatin(text[i+n]))
}
