// Package modelconfig validates runtime model routing for local and hosted execution.
package modelconfig

import (
	"errors"
	"github.com/Autumn-27/norma/llm"
	"net/url"
	"os"
	"strings"
)

func Resolve(base, format string, hosted bool, allowed string) (string, llm.Format, error) {
	f := llm.FormatOpenAI
	switch format {
	case "", "openai":
	case "openai-responses":
		f = llm.FormatOpenAIResponses
	case "anthropic":
		f = llm.FormatAnthropic
	default:
		return "", f, errors.New("TS_LLM_FORMAT must be openai, openai-responses or anthropic")
	}
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", f, errors.New("invalid model base URL")
	}
	if hosted {
		if u.Port() != "" {
			return "", f, errors.New("hosted gateway must not specify a custom port")
		}
		host := strings.ToLower(u.Hostname())
		original := strings.TrimSuffix(host, ".tsecbench.gw")
		if allowed == "" {
			allowed = "api.deepseek.com,api.moonshot.cn"
		} // only examples explicitly supplied in the platform instructions
		ok := false
		for _, h := range strings.Split(allowed, ",") {
			if strings.TrimSpace(strings.ToLower(h)) == original {
				ok = true
			}
		}
		if !ok {
			return "", f, errors.New("model host is not in TS_LLM_ALLOWED_HOSTS; configure it from the actual platform whitelist")
		}
		u.Host = original + ".tsecbench.gw"
		u.Scheme = "http"
	}
	return strings.TrimRight(u.String(), "/"), f, nil
}
func Runtime(base string) (string, llm.Format, error) {
	return Resolve(base, os.Getenv("TS_LLM_FORMAT"), os.Getenv("TS_HOSTED") == "1", os.Getenv("TS_LLM_ALLOWED_HOSTS"))
}
