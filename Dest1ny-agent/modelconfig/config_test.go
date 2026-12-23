package modelconfig

import "testing"

func TestGateway(t *testing.T) {
	for _, base := range []string{"https://api.deepseek.com/v1", "http://api.deepseek.com.tsecbench.gw/v1"} {
		got, _, err := Resolve(base, "openai", true, "")
		if err != nil || got != "http://api.deepseek.com.tsecbench.gw/v1" {
			t.Fatalf("%s: %s %v", base, got, err)
		}
	}
	for _, base := range []string{"https://example.org/v1", "https://api.deepseek.com.evil/v1", "https://api.deepseek.com:443/v1", "https://user:password@api.deepseek.com/v1"} {
		if _, _, err := Resolve(base, "openai", true, ""); err == nil {
			t.Fatalf("accepted %s", base)
		}
	}
}
func TestFormats(t *testing.T) {
	for _, format := range []string{"openai", "openai-responses", "anthropic"} {
		if _, _, err := Resolve("https://api.deepseek.com/v1", format, false, ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := Resolve("https://api.deepseek.com/v1", "invalid", false, ""); err == nil {
		t.Fatal("accepted invalid format")
	}
}
