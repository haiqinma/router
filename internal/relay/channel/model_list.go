package channel

import (
	"errors"
	"net/url"
	"strings"
)

// ResolveModelListURL derives the default model-list URL for an upstream API
// adapter. The response parser and authentication scheme remain adapter-owned.
func ResolveModelListURL(baseURL string, protocol string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = strings.TrimRight(BaseURLByProtocol(protocol), "/")
	}
	lower := strings.ToLower(base)
	switch NormalizeProtocolName(protocol) {
	case "minimax":
		for _, suffix := range []string{"/anthropic/v1", "/anthropic", "/v1"} {
			if strings.HasSuffix(base, suffix) {
				base = strings.TrimSuffix(base, suffix)
				break
			}
		}
		return base + "/v1/models"
	case "ali":
		if strings.HasSuffix(lower, "/compatible-mode/v1") {
			return base + "/models"
		}
		return base + "/compatible-mode/v1/models"
	case "deepseek":
		parsed, err := url.Parse(base)
		if err == nil && strings.TrimRight(parsed.Path, "/") == "/anthropic" {
			parsed.Path = ""
			parsed.RawPath = ""
			parsed.RawQuery = ""
			parsed.Fragment = ""
			base = strings.TrimRight(parsed.String(), "/")
		}
		return base + "/models"
	case "gemini":
		if strings.HasSuffix(lower, "/v1beta/openai") || strings.HasSuffix(lower, "/v1beta") || strings.HasSuffix(lower, "/v1") {
			return base + "/models"
		}
		return base + "/v1beta/models"
	case "zhipu":
		if strings.HasSuffix(lower, "/models") {
			return base
		}
		if strings.HasSuffix(lower, "/api/paas/v4") ||
			strings.HasSuffix(lower, "/api/v1") {
			return base + "/models"
		}
		return base + "/api/paas/v4/models"
	case "volcengine":
		if strings.HasSuffix(lower, "/api/v3") {
			return base + "/models"
		}
		return base + "/api/v3/models"
	}
	if strings.HasSuffix(lower, "/v1") ||
		strings.HasSuffix(lower, "/openai") ||
		strings.HasSuffix(lower, "/v1beta/openai") {
		return base + "/models"
	}
	return base + "/v1/models"
}

// ValidateModelListURLOverride keeps custom list requests on the configured
// API origin so a channel credential cannot be sent to an unrelated host.
func ValidateModelListURLOverride(baseURL string, protocol string, override string) error {
	value := strings.TrimSpace(override)
	if value == "" {
		return nil
	}
	parsed, err := url.Parse(value)
	if err != nil || !parsed.IsAbs() || parsed.Hostname() == "" || parsed.User != nil || parsed.Fragment != "" {
		return errors.New("模型列表地址必须是有效的绝对 URL")
	}
	if !strings.EqualFold(parsed.Scheme, "https") && !strings.EqualFold(parsed.Scheme, "http") {
		return errors.New("模型列表地址只支持 HTTP 或 HTTPS")
	}
	baseValue := strings.TrimSpace(baseURL)
	if baseValue == "" {
		baseValue = BaseURLByProtocol(protocol)
	}
	base, err := url.Parse(baseValue)
	if err != nil || base.Hostname() == "" {
		return errors.New("无法确定模型访问地址的主机")
	}
	if !sameURLOrigin(base, parsed) {
		return errors.New("模型列表地址必须与模型访问地址使用相同的协议和主机")
	}
	return nil
}

func sameURLOrigin(left *url.URL, right *url.URL) bool {
	if left == nil || right == nil {
		return false
	}
	leftPort := left.Port()
	if leftPort == "" {
		if strings.EqualFold(left.Scheme, "https") {
			leftPort = "443"
		} else if strings.EqualFold(left.Scheme, "http") {
			leftPort = "80"
		}
	}
	rightPort := right.Port()
	if rightPort == "" {
		if strings.EqualFold(right.Scheme, "https") {
			rightPort = "443"
		} else if strings.EqualFold(right.Scheme, "http") {
			rightPort = "80"
		}
	}
	return strings.EqualFold(left.Scheme, right.Scheme) &&
		strings.EqualFold(left.Hostname(), right.Hostname()) &&
		leftPort == rightPort
}
