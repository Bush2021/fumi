package app

import "testing"

func TestSignInCode(t *testing.T) {
	for _, c := range []struct{ subject, snippet, want string }{
		{"Your verification code", "Your code is 482913. It expires in 10 minutes.", "482913"},
		{"【某银行】验证码", "您的验证码为 8274，5分钟内有效。", "8274"},
		{"482913 is your sign-in code", "", "482913"},
		{"Sign in to GitHub", "Your one-time code: 123 456", "123456"},
		{"登录验证", "验证码：735102，请勿泄露", "735102"},
		{"Weekly digest", "Go 1.27.4 fixes security issues in 2026.", ""},
		{"Your November invoice", "Invoice 20261234 is due.", ""},
		{"Encoded files", "We encoded 123456 rows.", ""},
		{"Your code", "Released in 2026, the code is ready.", ""},
		{"Your code", "Order #48291344 shipped.", ""},
		{"PIN reset", "Your new PIN is 5821.", "5821"},
		{"Verification code", "Pay $1234.56 today, code 991100.", "991100"},
	} {
		if got := signInCode(c.subject, c.snippet); got != c.want {
			t.Errorf("signInCode(%q, %q) = %q, want %q", c.subject, c.snippet, got, c.want)
		}
	}
}
