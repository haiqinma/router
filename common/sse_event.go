package common

import "strings"

// ParseSSEEvent extracts the event name and logical data value from one SSE
// block. Data fields are joined with newlines and only one optional space
// after the colon is removed, as required by the event stream format.
func ParseSSEEvent(lines []string) (event, data string) {
	parts := make([]string, 0, 1)
	for _, line := range lines {
		line = strings.TrimSuffix(line, "\r")
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "event":
			event = value
		case "data":
			parts = append(parts, value)
		}
	}
	return event, strings.Join(parts, "\n")
}
