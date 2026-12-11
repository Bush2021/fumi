package locales

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// spoken are words of talk, which the written Chinese of the interface
// says otherwise: 无法 for 没能, 此 for 这个, 尚未 for 还没.
var spoken = []string{"没能", "这个", "那个", "还没", "一下", "吧", "呢", "啦", "搞", "啥"}

func TestWrittenChinese(t *testing.T) {
	b, err := os.ReadFile("zh-Hans.json")
	if err != nil {
		t.Fatal(err)
	}
	var messages map[string]any
	if err := json.Unmarshal(b, &messages); err != nil {
		t.Fatal(err)
	}
	for key, v := range messages {
		text, ok := v.(string)
		if !ok || strings.HasPrefix(key, "@") {
			continue
		}
		for _, w := range spoken {
			if strings.Contains(text, w) {
				t.Errorf("%s says %q: %s", key, w, text)
			}
		}
	}
}
