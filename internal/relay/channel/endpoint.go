package channel

import "strings"

// NativeEndpointAdapterProtocol resolves a named provider implementation.
// Empty and unknown names are configuration errors.
func NativeEndpointAdapterProtocol(adapter string) (int, bool) {
	protocol, ok := protocolNameToType[strings.ToLower(strings.TrimSpace(adapter))]
	return protocol, ok && ToAPIType(protocol) >= 0
}

// InitialEndpointAdapter is used when creating endpoint configuration.
// Live platform requests must load the saved binding.
func InitialEndpointAdapter(protocol int) string {
	if ToAPIType(protocol) < 0 {
		return ""
	}
	return ProtocolByType(protocol)
}
