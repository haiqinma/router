package openai

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/yeying-community/router/common"
	commonrender "github.com/yeying-community/router/common/render"
	"github.com/yeying-community/router/internal/relay/outputlimit"
)

const responsesSequenceOffsetContextKey = "responses_sequence_number_offset"

func init() {
	outputlimit.RegisterSSEPayloadTransformer(transformSSEPayload)
	commonrender.RegisterStringDataHandler(outputlimit.RenderSSEData)
}

func writeResponsesSSEEvent(c *gin.Context, lines []string, event, model string) error {
	if c.Request != nil {
		if err := c.Request.Context().Err(); err != nil {
			return err
		}
	}
	dataLineIndexes := make([]int, 0, 1)
	for index, line := range lines {
		if strings.HasPrefix(line, "data:") {
			dataLineIndexes = append(dataLineIndexes, index)
		}
	}
	if len(dataLineIndexes) == 0 {
		return writeRawSSEEvent(c, lines)
	}
	// The SSE protocol joins multiple data fields with newlines before the
	// client parses the event. Decode that logical payload as one JSON value so
	// a valid multi-line event cannot bypass output limiting.
	_, data := common.ParseSSEEvent(lines)
	data = strings.TrimSpace(data)
	limiter := outputlimit.FromContext(c)
	if limiter != nil && limiter.Enabled() && (event == "" || event == "message") {
		var envelope struct {
			Type string `json:"type"`
		}
		if json.Unmarshal([]byte(data), &envelope) == nil && envelope.Type != "" {
			event = envelope.Type
		}
	}
	iterator, limited, err := outputlimit.TransformSSEPayload(limiter, []byte(data), event, model)
	if err != nil {
		return err
	}
	if !limited || iterator == nil {
		if strings.HasPrefix(event, "response.") {
			if offset := responsesSequenceOffset(c); offset > 0 {
				payload, hasSequence, err := shiftResponsesSequence([]byte(data), offset)
				if err != nil {
					return err
				}
				if hasSequence {
					lines[dataLineIndexes[0]] = "data: " + string(payload)
					lines = omitSSEDataLines(lines, dataLineIndexes[1:])
				}
			}
		}
		return writeRawSSEEvent(c, lines)
	}
	sequenceOffset := responsesSequenceOffset(c)
	sequenceChunkCount := int64(0)
	for {
		payload, tokens, ok, err := iterator.Next()
		if err != nil {
			return err
		}
		if !ok {
			if sequenceChunkCount > 1 {
				c.Set(responsesSequenceOffsetContextKey, sequenceOffset+sequenceChunkCount-1)
			}
			return nil
		}
		if strings.HasPrefix(event, "response.") {
			var hasSequence bool
			payload, hasSequence, err = shiftResponsesSequence(payload, sequenceOffset+sequenceChunkCount)
			if err != nil {
				return err
			}
			if hasSequence {
				sequenceChunkCount++
			}
		}
		if err := limiter.Wait(c.Request.Context(), tokens); err != nil {
			return err
		}
		for lineIndex, line := range lines {
			if lineIndex == dataLineIndexes[0] {
				line = "data: " + string(payload)
			} else if containsSSELineIndex(dataLineIndexes[1:], lineIndex) {
				continue
			}
			if _, err := c.Writer.WriteString(line + "\n"); err != nil {
				return err
			}
		}
		if _, err := c.Writer.WriteString("\n"); err != nil {
			return err
		}
		c.Writer.Flush()
	}
}

func containsSSELineIndex(indexes []int, target int) bool {
	for _, index := range indexes {
		if index == target {
			return true
		}
	}
	return false
}

func omitSSEDataLines(lines []string, indexes []int) []string {
	if len(indexes) == 0 {
		return lines
	}
	omitted := make(map[int]struct{}, len(indexes))
	for _, index := range indexes {
		omitted[index] = struct{}{}
	}
	result := make([]string, 0, len(lines)-len(indexes))
	for index, line := range lines {
		if _, skip := omitted[index]; !skip {
			result = append(result, line)
		}
	}
	return result
}

func WriteThrottledSSEEvent(c *gin.Context, lines []string, event, model string) error {
	return writeResponsesSSEEvent(c, lines, event, model)
}

func writeRawSSEEvent(c *gin.Context, lines []string) error {
	for _, line := range lines {
		if _, err := c.Writer.WriteString(line + "\n"); err != nil {
			return err
		}
	}
	if _, err := c.Writer.WriteString("\n"); err != nil {
		return err
	}
	c.Writer.Flush()
	return nil
}

type streamTextTarget struct {
	path   []any
	text   string
	offset int
}

type streamPayloadIterator struct {
	root        map[string]any
	targets     []streamTextTarget
	targetIndex int
	model       string
	maxTokens   int
	emitted     int
}

func limitedSSEPayloads(c *gin.Context, event string, payload []byte, model string) ([][]byte, []int, bool, error) {
	limiter := outputlimit.FromContext(c)
	if limiter == nil || !limiter.Enabled() {
		return nil, nil, false, nil
	}
	iterator, limited, err := transformSSEPayload(payload, event, model, limiter.MaxChunkTokens())
	if err != nil || !limited {
		return nil, nil, limited, err
	}
	payloads := make([][]byte, 0)
	costs := make([]int, 0)
	for {
		chunk, tokens, ok, nextErr := iterator.Next()
		if nextErr != nil {
			return nil, nil, false, nextErr
		}
		if !ok {
			return payloads, costs, true, nil
		}
		payloads = append(payloads, chunk)
		costs = append(costs, tokens)
	}
}

func responsesSequenceOffset(c *gin.Context) int64 {
	if c == nil {
		return 0
	}
	value, exists := c.Get(responsesSequenceOffsetContextKey)
	if !exists {
		return 0
	}
	switch typed := value.(type) {
	case int64:
		return typed
	case int:
		return int64(typed)
	default:
		return 0
	}
}

// shiftResponsesSequence applies the per-stream offset created when one
// upstream Responses delta is emitted as several valid delta events.
func shiftResponsesSequence(payload []byte, offset int64) ([]byte, bool, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		return nil, false, err
	}
	rawSequence, exists := fields["sequence_number"]
	if !exists {
		return payload, false, nil
	}
	sequence, err := strconv.ParseInt(strings.TrimSpace(string(rawSequence)), 10, 64)
	if err != nil {
		return nil, false, fmt.Errorf("invalid Responses sequence_number %s: %w", rawSequence, err)
	}
	encodedSequence, err := json.Marshal(sequence + offset)
	if err != nil {
		return nil, false, err
	}
	fields["sequence_number"] = encodedSequence
	encoded, err := json.Marshal(fields)
	if err != nil {
		return nil, false, err
	}
	return encoded, true, nil
}

func transformSSEPayload(payload []byte, event, model string, maxTokens int) (outputlimit.SSEPayloadIterator, bool, error) {
	if maxTokens <= 0 {
		return nil, false, nil
	}
	var root map[string]any
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.UseNumber()
	if err := decoder.Decode(&root); err != nil {
		return nil, false, nil
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, false, nil
	}
	if event == "" || event == "message" {
		if payloadType, ok := root["type"].(string); ok {
			event = payloadType
		}
	}
	targets := make([]streamTextTarget, 0, 4)
	addTarget := func(path []any, text string) {
		if text != "" {
			targets = append(targets, streamTextTarget{path: path, text: text})
		}
	}

	if strings.HasPrefix(event, "response.") {
		switch event {
		case "response.output_text.delta", "response.reasoning_text.delta", "response.reasoning_summary_text.delta", "response.refusal.delta", "response.function_call_arguments.delta", "response.code_interpreter_call_code.delta":
			if delta, ok := root["delta"].(string); ok {
				addTarget([]any{"delta"}, delta)
			}
		}
	} else if event == "content_block_delta" {
		delta, _ := root["delta"].(map[string]any)
		if delta != nil {
			switch delta["type"] {
			case "text_delta":
				if text, ok := delta["text"].(string); ok {
					addTarget([]any{"delta", "text"}, text)
				}
			case "thinking_delta":
				if thinking, ok := delta["thinking"].(string); ok {
					addTarget([]any{"delta", "thinking"}, thinking)
				}
			case "input_json_delta":
				if text, ok := delta["partial_json"].(string); ok {
					addTarget([]any{"delta", "partial_json"}, text)
				}
			}
		}
	} else if choices, ok := root["choices"].([]any); ok {
		for choiceIndex, rawChoice := range choices {
			choice, _ := rawChoice.(map[string]any)
			if choice == nil {
				continue
			}
			if text, ok := choice["text"].(string); ok {
				addTarget([]any{"choices", choiceIndex, "text"}, text)
			}
			delta, _ := choice["delta"].(map[string]any)
			if delta == nil {
				continue
			}
			if text, ok := delta["content"].(string); ok {
				addTarget([]any{"choices", choiceIndex, "delta", "content"}, text)
			}
			if text, ok := delta["reasoning_content"].(string); ok {
				addTarget([]any{"choices", choiceIndex, "delta", "reasoning_content"}, text)
			}
			if text, ok := delta["reasoning"].(string); ok {
				addTarget([]any{"choices", choiceIndex, "delta", "reasoning"}, text)
			}
			if text, ok := delta["refusal"].(string); ok {
				addTarget([]any{"choices", choiceIndex, "delta", "refusal"}, text)
			}
			if content, ok := delta["content"].([]any); ok {
				for contentIndex, rawContent := range content {
					contentPart, _ := rawContent.(map[string]any)
					if contentPart == nil {
						continue
					}
					if text, ok := contentPart["text"].(string); ok {
						addTarget([]any{"choices", choiceIndex, "delta", "content", contentIndex, "text"}, text)
					}
				}
			}
			if toolCalls, ok := delta["tool_calls"].([]any); ok {
				for toolIndex, rawTool := range toolCalls {
					tool, _ := rawTool.(map[string]any)
					function, _ := tool["function"].(map[string]any)
					if function != nil {
						if text, ok := function["arguments"].(string); ok {
							addTarget([]any{"choices", choiceIndex, "delta", "tool_calls", toolIndex, "function", "arguments"}, text)
						}
					}
				}
			}
			if function, ok := delta["function_call"].(map[string]any); ok {
				if text, ok := function["arguments"].(string); ok {
					addTarget([]any{"choices", choiceIndex, "delta", "function_call", "arguments"}, text)
				}
			}
		}
	}
	if len(targets) == 0 {
		return nil, false, nil
	}
	for _, target := range targets {
		if err := setJSONPath(root, target.path, ""); err != nil {
			return nil, false, err
		}
	}
	return &streamPayloadIterator{root: root, targets: targets, model: model, maxTokens: maxTokens}, true, nil
}

func (iterator *streamPayloadIterator) Next() ([]byte, int, bool, error) {
	for iterator.targetIndex < len(iterator.targets) {
		target := &iterator.targets[iterator.targetIndex]
		if target.offset >= len(target.text) {
			iterator.targetIndex++
			continue
		}
		end := nextTextChunkEnd(target.text, target.offset, iterator.model, iterator.maxTokens)
		if end <= target.offset {
			return nil, 0, false, fmt.Errorf("text chunk iterator did not advance")
		}
		chunk := target.text[target.offset:end]
		target.offset = end
		tokens := CountTokenText(chunk, iterator.model)
		clone := cloneStreamJSON(iterator.root).(map[string]any)
		for clearIndex, clearTarget := range iterator.targets {
			part := ""
			if clearIndex == iterator.targetIndex {
				part = chunk
			}
			if err := setJSONPath(clone, clearTarget.path, part); err != nil {
				return nil, 0, false, err
			}
		}
		first := iterator.emitted == 0
		last := iterator.targetIndex == len(iterator.targets)-1 && target.offset == len(target.text)
		prepareSplitChoicesPayload(clone, first, last)
		encodedChunk, err := json.Marshal(clone)
		if err != nil {
			return nil, 0, false, err
		}
		iterator.emitted++
		return encodedChunk, tokens, true, nil
	}
	return nil, 0, false, nil
}

// cloneStreamJSON keeps json.Number values intact and avoids serializing the
// entire envelope twice for every small output increment.
func cloneStreamJSON(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		clone := make(map[string]any, len(typed))
		for key, child := range typed {
			clone[key] = cloneStreamJSON(child)
		}
		return clone
	case []any:
		clone := make([]any, len(typed))
		for index, child := range typed {
			clone[index] = cloneStreamJSON(child)
		}
		return clone
	default:
		return value
	}
}

// A Chat delta is merged by clients, including the string fragments in tool
// names and IDs. Repeating the full envelope for every split corrupts those
// fields. Keep initial metadata once and terminal metadata after all content.
func prepareSplitChoicesPayload(root map[string]any, first, last bool) {
	choices, ok := root["choices"].([]any)
	if !ok || (first && last) {
		return
	}
	if !first {
		retainStreamFields(root, "id", "object", "created", "model", "system_fingerprint", "service_tier", "choices", "usage")
	}
	if !last {
		delete(root, "usage")
	}
	for _, rawChoice := range choices {
		choice, ok := rawChoice.(map[string]any)
		if !ok {
			continue
		}
		if !first {
			retainStreamFields(choice, "index", "text", "delta", "finish_reason", "logprobs")
		}
		if !last {
			for _, field := range []string{"finish_reason", "logprobs"} {
				if _, exists := choice[field]; exists {
					choice[field] = nil
				}
			}
		}
		if first {
			continue
		}
		delta, ok := choice["delta"].(map[string]any)
		if !ok {
			continue
		}
		retainStreamFields(delta, "content", "reasoning_content", "reasoning", "refusal", "tool_calls", "function_call")
		if parts, ok := delta["content"].([]any); ok {
			textParts := make([]any, 0, len(parts))
			for _, rawPart := range parts {
				part, ok := rawPart.(map[string]any)
				if !ok {
					continue
				}
				if _, ok := part["text"].(string); !ok {
					continue
				}
				retainStreamFields(part, "index", "type", "text")
				textParts = append(textParts, part)
			}
			delta["content"] = textParts
		}
		if calls, ok := delta["tool_calls"].([]any); ok {
			for _, rawCall := range calls {
				call, ok := rawCall.(map[string]any)
				if !ok {
					continue
				}
				retainStreamFields(call, "index", "function")
				if function, ok := call["function"].(map[string]any); ok {
					retainStreamFields(function, "arguments")
				}
			}
		}
		if function, ok := delta["function_call"].(map[string]any); ok {
			retainStreamFields(function, "arguments")
		}
	}
}

func retainStreamFields(object map[string]any, fields ...string) {
	for key := range object {
		keep := false
		for _, field := range fields {
			if key == field {
				keep = true
				break
			}
		}
		if !keep {
			delete(object, key)
		}
	}
}

func nextTextChunkEnd(text string, start int, model string, maxTokens int) int {
	if start >= len(text) {
		return len(text)
	}
	nextRuneEnd := func(offset int) int {
		_, size := utf8.DecodeRuneInString(text[offset:])
		if size == 0 {
			return len(text)
		}
		return offset + size
	}
	firstEnd := nextRuneEnd(start)
	remaining := len(text) - start
	span := remaining
	if maxTokens <= int(^uint(0)>>1)/4 {
		span = maxTokens * 4
	}
	if span < 4 {
		span = 4
	}
	if span > remaining {
		span = remaining
	}
	best := start
	for attempt := 0; attempt < 5; attempt++ {
		candidate := runeBoundaryAtOrBefore(text, start, start+span)
		if candidate <= start {
			candidate = firstEnd
		}
		cost := CountTokenText(text[start:candidate], model)
		if cost <= maxTokens {
			best = candidate
			if candidate == len(text) || float64(cost) >= float64(maxTokens)*0.9 {
				return best
			}
			factor := (float64(maxTokens) + 1) / float64(maxInt(cost, 1))
			span = int(float64(candidate-start) * factor)
			if span <= candidate-start {
				span = candidate - start + 1
			}
		} else {
			factor := float64(maxTokens) / float64(cost) * 0.95
			span = int(float64(candidate-start) * factor)
			if span >= candidate-start {
				span = candidate - start - 1
			}
		}
		if span < 1 {
			span = 1
		}
		if span > remaining {
			span = remaining
		}
	}
	if best > start {
		return best
	}
	return firstEnd
}

func maxInt(left, right int) int {
	if left > right {
		return left
	}
	return right
}

func runeBoundaryAtOrBefore(text string, floor, candidate int) int {
	if candidate >= len(text) {
		return len(text)
	}
	for candidate > floor && !utf8.RuneStart(text[candidate]) {
		candidate--
	}
	return candidate
}

func setJSONPath(root any, path []any, value string) error {
	if len(path) == 0 {
		return fmt.Errorf("empty stream text path")
	}
	current := root
	for _, part := range path[:len(path)-1] {
		switch key := part.(type) {
		case string:
			object, ok := current.(map[string]any)
			if !ok {
				return fmt.Errorf("stream text path %v is not an object", key)
			}
			current = object[key]
		case int:
			array, ok := current.([]any)
			if !ok || key < 0 || key >= len(array) {
				return fmt.Errorf("stream text path index %d is unavailable", key)
			}
			current = array[key]
		default:
			return fmt.Errorf("unsupported stream text path element %T", part)
		}
	}
	last := path[len(path)-1]
	switch key := last.(type) {
	case string:
		object, ok := current.(map[string]any)
		if !ok {
			return fmt.Errorf("stream text path %q is not an object", key)
		}
		object[key] = value
	case int:
		array, ok := current.([]any)
		if !ok || key < 0 || key >= len(array) {
			return fmt.Errorf("stream text path index %d is unavailable", key)
		}
		array[key] = value
	default:
		return fmt.Errorf("unsupported stream text path element %T", last)
	}
	return nil
}
