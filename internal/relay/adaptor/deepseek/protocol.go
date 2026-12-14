package deepseek

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
)

const BaseURL = "https://api.deepseek.com"

func MessagesURL(baseURL string) string {
	return strings.TrimRight(strings.TrimSpace(baseURL), "/") + "/anthropic/v1/messages"
}

func SetupMessagesRequestHeader(req *http.Request, apiKey string) {
	req.Header.Del("Authorization")
	req.Header.Set("x-api-key", apiKey)
	req.Header.Set("anthropic-version", "2023-06-01")
}

func IsOfficialURL(parsed *url.URL) bool {
	return strings.EqualFold(parsed.Hostname(), "api.deepseek.com")
}

func ModelsURL(baseURL string) string {
	return strings.TrimRight(strings.TrimSpace(baseURL), "/") + "/models"
}

func VerificationURL(parsed *url.URL, anthropic bool) (string, error) {
	if anthropic {
		if strings.TrimRight(parsed.Path, "/") != "/anthropic" {
			return "", errors.New("DeepSeek Anthropic Base URL 必须使用 https://api.deepseek.com/anthropic")
		}
		parsed.Path = ""
	}
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return ModelsURL(parsed.String()), nil
}
