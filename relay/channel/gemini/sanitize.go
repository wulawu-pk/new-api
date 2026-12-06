package gemini

import (
	"bytes"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// peroai fork: a native Gemini body from the upstream is passed through to
// native-format clients. Customers must not be able to tell there is another
// relay behind us, so the body is rebuilt from an allow-list of Google's public
// generateContent schema instead of deleting known extras: anything the
// upstream adds (billing_usage, turnToken, usageMetadata.unit, future fields)
// is dropped by default. Free-form customer data (part text, function
// arguments, inline data, thought signatures) is copied verbatim.
//
// usageMetadata keeps only the top-level counts. The upstream rescales the
// totals but not the per-modality details, so emitting both lets a customer
// derive the conversion factor; the details are optional in Google's schema.

type jsonFilter func(raw string) string

func keep(raw string) string { return raw }

// Protocol leaves accept scalar values only. Function arguments and responses
// have customer-defined schemas and deliberately bypass this restriction.
func scalar(raw string) string {
	if gjson.Parse(raw).Type == gjson.JSON {
		return "null"
	}
	return raw
}

func scalars(raw string) string {
	v := gjson.Parse(raw)
	if !v.IsArray() {
		return "[]"
	}
	for _, item := range v.Array() {
		if item.Type == gjson.JSON {
			return "[]"
		}
	}
	return raw
}

func fields(names ...string) map[string]jsonFilter {
	keys := make(map[string]jsonFilter, len(names))
	for _, name := range names {
		keys[name] = scalar
	}
	return keys
}

func object(keys map[string]jsonFilter) jsonFilter {
	return func(raw string) string { return filterObject(raw, keys) }
}
func objects(keys map[string]jsonFilter) jsonFilter {
	return func(raw string) string { return filterArray(raw, keys) }
}

var mediaKeys = map[string]jsonFilter{
	"inlineData": object(fields("mimeType", "data", "displayName")),
	"fileData":   object(fields("mimeType", "fileUri", "displayName")),
}
var geminiPartKeys = map[string]jsonFilter{
	"text": scalar, "thought": scalar, "thoughtSignature": scalar,
	"inlineData": mediaKeys["inlineData"], "fileData": mediaKeys["fileData"],
	"functionCall": object(map[string]jsonFilter{
		"id": scalar, "name": scalar, "args": keep, "willContinue": scalar,
		"partialArgs": objects(fields("jsonPath", "numberValue", "stringValue", "boolValue", "nullValue", "willContinue")),
	}),
	"functionResponse": object(map[string]jsonFilter{
		"id": scalar, "name": scalar, "response": keep, "willContinue": scalar, "scheduling": scalar, "parts": objects(mediaKeys),
	}),
	"executableCode": object(fields("language", "code")), "codeExecutionResult": object(fields("outcome", "output")),
	"videoMetadata": object(fields("startOffset", "endOffset", "fps")), "mediaResolution": object(fields("level", "numTokens")),
}

var safetyRatings = objects(fields("category", "probability", "probabilityScore", "severity", "severityScore", "blocked", "overwrittenThreshold"))
var groundingMetadata = object(map[string]jsonFilter{
	"webSearchQueries": scalars, "imageSearchQueries": scalars, "retrievalQueries": scalars, "googleMapsWidgetContextToken": scalar,
	"searchEntryPoint":   object(fields("renderedContent", "sdkBlob")),
	"retrievalMetadata":  object(fields("googleSearchDynamicRetrievalScore")),
	"sourceFlaggingUris": objects(fields("sourceId", "flagContentUri")),
	"groundingChunks": objects(map[string]jsonFilter{
		"web": object(fields("uri", "title", "domain")), "image": object(fields("sourceUri", "imageUri", "title", "domain")),
		"retrievedContext": object(fields("uri", "title", "text", "documentName", "fileSearchStore")),
		"maps": object(map[string]jsonFilter{"uri": scalar, "title": scalar, "text": scalar, "placeId": scalar,
			"placeAnswerSources": object(map[string]jsonFilter{"reviewSnippets": objects(fields("reviewId", "googleMapsUri", "title"))})}),
	}),
	"groundingSupports": objects(map[string]jsonFilter{
		"segment": object(fields("partIndex", "startIndex", "endIndex", "text")), "groundingChunkIndices": scalars, "confidenceScores": scalars,
	}),
})
var logprobCandidates = objects(fields("token", "tokenId", "logProbability"))

var geminiUsageKeys = fields("promptTokenCount", "candidatesTokenCount", "totalTokenCount", "thoughtsTokenCount", "cachedContentTokenCount", "toolUsePromptTokenCount")

var geminiContentKeys = map[string]jsonFilter{"role": scalar, "parts": objects(geminiPartKeys)}
var geminiCandidateKeys = map[string]jsonFilter{
	"content": object(geminiContentKeys), "finishReason": scalar, "index": scalar, "tokenCount": scalar,
	"safetyRatings": safetyRatings, "groundingMetadata": groundingMetadata, "avgLogprobs": scalar,
	"citationMetadata": object(map[string]jsonFilter{"citationSources": objects(map[string]jsonFilter{
		"startIndex": scalar, "endIndex": scalar, "uri": scalar, "license": scalar,
		"publicationDate": object(fields("year", "month", "day")),
	})}),
	"urlContextMetadata": object(map[string]jsonFilter{"urlMetadata": objects(fields("retrievedUrl", "urlRetrievalStatus"))}),
	"logprobsResult":     object(map[string]jsonFilter{"topCandidates": objects(map[string]jsonFilter{"candidates": logprobCandidates}), "chosenCandidates": logprobCandidates, "logProbabilitySum": scalar}),
}

var geminiPromptFeedbackKeys = map[string]jsonFilter{
	"blockReason":   func(raw string) string { return strconv.Quote(publicBlockReason(gjson.Parse(raw).String())) },
	"safetyRatings": safetyRatings,
}

func geminiResponseKeys(withUsage bool) map[string]jsonFilter {
	keys := map[string]jsonFilter{
		"candidates":     func(raw string) string { return filterArray(raw, geminiCandidateKeys) },
		"promptFeedback": func(raw string) string { return filterObject(raw, geminiPromptFeedbackKeys) },
		"modelVersion":   scalar,
		"responseId":     scalar,
	}
	if withUsage {
		keys["usageMetadata"] = func(raw string) string { return filterObject(raw, geminiUsageKeys) }
	}
	return keys
}

func geminiCamelCaseBuf(name string, buf []byte) (string, bool) {
	if strings.IndexByte(name, '_') < 0 {
		return name, false
	}
	out := buf[:0]
	upperNext := false
	segLen := 0
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c == '_' {
			if segLen == 0 {
				return name, false
			}
			upperNext = true
			segLen = 0
			continue
		}
		if upperNext && c >= 'a' && c <= 'z' {
			c = c - 'a' + 'A'
		}
		upperNext = false
		segLen++
		out = append(out, c)
	}
	if segLen == 0 {
		return name, false
	}
	return helper.BytesToStringRO(out), true
}
func geminiCamelCase(name string) string {
	if !strings.Contains(name, "_") {
		return name
	}
	var result strings.Builder
	first := true
	for part := range strings.SplitSeq(name, "_") {
		if part == "" {
			return name
		}
		if !first && part[0] >= 'a' && part[0] <= 'z' {
			result.WriteByte(part[0] - 'a' + 'A')
			part = part[1:]
		}
		result.WriteString(part)
		first = false
	}
	return result.String()
}

// Match the DTO decoder's case folding and the public projection's aliases.
// Business objects are opaque and are never inspected or re-encoded.
func ambiguousGeminiFields(v gjson.Result, parent string, depth int, alias func(gjson.Result, string)) bool {
	if v.Type != gjson.JSON {
		return false
	}
	if depth > 128 {
		return true
	}
	seen := map[string]bool{}
	ambiguous := false
	v.ForEach(func(k, item gjson.Result) bool {
		name := geminiCamelCase(k.String())
		if v.IsObject() {
			key := strings.ToLower(name)
			if seen[key] {
				ambiguous = true
				return false
			}
			seen[key] = true
		}
		if (parent == "functionCall" && name == "args") || (parent == "functionResponse" && name == "response") {
			return true
		}
		if alias != nil && k.Str != name && v.IsObject() {
			alias(k, name)
		}
		childAlias := alias
		if k.Str == "billing_usage" {
			childAlias = nil
		}
		ambiguous = ambiguousGeminiFields(item, name, depth+1, childAlias)
		return !ambiguous
	})
	return ambiguous
}

// filterObject rebuilds a JSON object with only the allowed keys, in their
// original order, keeping the first occurrence of a duplicated key.
func filterObject(raw string, allowed map[string]jsonFilter) string {
	obj := gjson.Parse(raw)
	if !obj.IsObject() {
		return "{}"
	}
	var b bytes.Buffer
	b.WriteByte('{')
	seen := map[string]bool{}
	obj.ForEach(func(k, v gjson.Result) bool {
		name := k.String()
		filter, ok := allowed[name]
		if !ok && strings.Contains(name, "_") {
			name = geminiCamelCase(name)
			filter, ok = allowed[name]
		}
		if !ok || seen[name] {
			return true
		}
		seen[name] = true
		if b.Len() > 1 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.Quote(name))
		b.WriteByte(':')
		b.WriteString(filter(v.Raw))
		return true
	})
	b.WriteByte('}')
	return b.String()
}

func filterArray(raw string, itemKeys map[string]jsonFilter) string {
	arr := gjson.Parse(raw)
	if !arr.IsArray() {
		return "[]"
	}
	var b bytes.Buffer
	b.WriteByte('[')
	n := 0
	arr.ForEach(func(_, v gjson.Result) bool {
		if !v.IsObject() {
			return true
		}
		if n > 0 {
			b.WriteByte(',')
		}
		b.WriteString(filterObject(v.Raw, itemKeys))
		n++
		return true
	})
	b.WriteByte(']')
	return b.String()
}

// Project usage after Claude conversion, which may synthesize billing details.
func publicClaudeJSON(response *dto.ClaudeResponse) ([]byte, error) {
	data, err := common.Marshal(response)
	if err != nil {
		return nil, err
	}
	for _, path := range []string{"usage", "message.usage"} {
		if usage := gjson.GetBytes(data, path); usage.IsObject() {
			public := filterObject(usage.Raw, publicClaudeUsageKeys)
			data, err = sjson.SetRawBytes(data, path, []byte(public))
			if err != nil {
				return nil, err
			}
		}
	}
	return data, nil
}

var publicClaudeUsageKeys = fields("input_tokens", "output_tokens", "cache_read_input_tokens", "cache_creation_input_tokens")

type geminiFieldKind uint8

const (
	gkScalar geminiFieldKind = iota
	gkKeep
	gkScalars
	gkObject
	gkArray
	gkBlockReason
)

type compiledGeminiField struct {
	bit        uint64
	quotedName string
	kind       geminiFieldKind
	child      *compiledGeminiSchema
}

type compiledGeminiSchema struct {
	fields map[string]compiledGeminiField
}

func compileGeminiScalarFields(names ...string) *compiledGeminiSchema {
	m := make(map[string]compiledGeminiField, len(names))
	for i, name := range names {
		m[name] = compiledGeminiField{
			bit:        1 << i,
			quotedName: strconv.Quote(name),
			kind:       gkScalar,
		}
	}
	return &compiledGeminiSchema{fields: m}
}

type geminiFieldDef struct {
	name  string
	kind  geminiFieldKind
	child *compiledGeminiSchema
}

func compileGeminiSchema(defs ...geminiFieldDef) *compiledGeminiSchema {
	m := make(map[string]compiledGeminiField, len(defs))
	for i, d := range defs {
		m[d.name] = compiledGeminiField{
			bit:        1 << i,
			quotedName: strconv.Quote(d.name),
			kind:       d.kind,
			child:      d.child,
		}
	}
	return &compiledGeminiSchema{fields: m}
}

var (
	compiledGeminiUsageSchema      *compiledGeminiSchema
	compiledGeminiResponseNoUsage  *compiledGeminiSchema
	compiledGeminiResponseWithUse  *compiledGeminiSchema
	compiledGeminiEmbeddingSchema  *compiledGeminiSchema
	compiledGeminiPublicUsage      *compiledGeminiSchema
	compiledGeminiPublicClaude     *compiledGeminiSchema
	geminiAliasProtocolKeySet      map[string]bool
)

func init() {
	inlineDataSchema := compileGeminiScalarFields("mimeType", "data", "displayName")
	fileDataSchema := compileGeminiScalarFields("mimeType", "fileUri", "displayName")
	mediaSchema := compileGeminiSchema(
		geminiFieldDef{"inlineData", gkObject, inlineDataSchema},
		geminiFieldDef{"fileData", gkObject, fileDataSchema},
	)
	partialArgsSchema := compileGeminiScalarFields("jsonPath", "numberValue", "stringValue", "boolValue", "nullValue", "willContinue")
	partSchema := compileGeminiSchema(
		geminiFieldDef{"text", gkScalar, nil},
		geminiFieldDef{"thought", gkScalar, nil},
		geminiFieldDef{"thoughtSignature", gkScalar, nil},
		geminiFieldDef{"inlineData", gkObject, inlineDataSchema},
		geminiFieldDef{"fileData", gkObject, fileDataSchema},
		geminiFieldDef{"functionCall", gkObject, compileGeminiSchema(
			geminiFieldDef{"id", gkScalar, nil},
			geminiFieldDef{"name", gkScalar, nil},
			geminiFieldDef{"args", gkKeep, nil},
			geminiFieldDef{"willContinue", gkScalar, nil},
			geminiFieldDef{"partialArgs", gkArray, partialArgsSchema},
		)},
		geminiFieldDef{"functionResponse", gkObject, compileGeminiSchema(
			geminiFieldDef{"id", gkScalar, nil},
			geminiFieldDef{"name", gkScalar, nil},
			geminiFieldDef{"response", gkKeep, nil},
			geminiFieldDef{"willContinue", gkScalar, nil},
			geminiFieldDef{"scheduling", gkScalar, nil},
			geminiFieldDef{"parts", gkArray, mediaSchema},
		)},
		geminiFieldDef{"executableCode", gkObject, compileGeminiScalarFields("language", "code")},
		geminiFieldDef{"codeExecutionResult", gkObject, compileGeminiScalarFields("outcome", "output")},
		geminiFieldDef{"videoMetadata", gkObject, compileGeminiScalarFields("startOffset", "endOffset", "fps")},
		geminiFieldDef{"mediaResolution", gkObject, compileGeminiScalarFields("level", "numTokens")},
	)
	safetyRatingsSchema := compileGeminiScalarFields("category", "probability", "probabilityScore", "severity", "severityScore", "blocked", "overwrittenThreshold")
	groundingSchema := compileGeminiSchema(
		geminiFieldDef{"webSearchQueries", gkScalars, nil},
		geminiFieldDef{"imageSearchQueries", gkScalars, nil},
		geminiFieldDef{"retrievalQueries", gkScalars, nil},
		geminiFieldDef{"googleMapsWidgetContextToken", gkScalar, nil},
		geminiFieldDef{"searchEntryPoint", gkObject, compileGeminiScalarFields("renderedContent", "sdkBlob")},
		geminiFieldDef{"retrievalMetadata", gkObject, compileGeminiScalarFields("googleSearchDynamicRetrievalScore")},
		geminiFieldDef{"sourceFlaggingUris", gkArray, compileGeminiScalarFields("sourceId", "flagContentUri")},
		geminiFieldDef{"groundingChunks", gkArray, compileGeminiSchema(
			geminiFieldDef{"web", gkObject, compileGeminiScalarFields("uri", "title", "domain")},
			geminiFieldDef{"image", gkObject, compileGeminiScalarFields("sourceUri", "imageUri", "title", "domain")},
			geminiFieldDef{"retrievedContext", gkObject, compileGeminiScalarFields("uri", "title", "text", "documentName", "fileSearchStore")},
			geminiFieldDef{"maps", gkObject, compileGeminiSchema(
				geminiFieldDef{"uri", gkScalar, nil},
				geminiFieldDef{"title", gkScalar, nil},
				geminiFieldDef{"text", gkScalar, nil},
				geminiFieldDef{"placeId", gkScalar, nil},
				geminiFieldDef{"placeAnswerSources", gkObject, compileGeminiSchema(
					geminiFieldDef{"reviewSnippets", gkArray, compileGeminiScalarFields("reviewId", "googleMapsUri", "title")},
				)},
			)},
		)},
		geminiFieldDef{"groundingSupports", gkArray, compileGeminiSchema(
			geminiFieldDef{"segment", gkObject, compileGeminiScalarFields("partIndex", "startIndex", "endIndex", "text")},
			geminiFieldDef{"groundingChunkIndices", gkScalars, nil},
			geminiFieldDef{"confidenceScores", gkScalars, nil},
		)},
	)
	logprobCandSchema := compileGeminiScalarFields("token", "tokenId", "logProbability")
	compiledGeminiUsageSchema = compileGeminiScalarFields("promptTokenCount", "candidatesTokenCount", "totalTokenCount", "thoughtsTokenCount", "cachedContentTokenCount", "toolUsePromptTokenCount")
	contentSchema := compileGeminiSchema(
		geminiFieldDef{"role", gkScalar, nil},
		geminiFieldDef{"parts", gkArray, partSchema},
	)
	candidateSchema := compileGeminiSchema(
		geminiFieldDef{"content", gkObject, contentSchema},
		geminiFieldDef{"finishReason", gkScalar, nil},
		geminiFieldDef{"index", gkScalar, nil},
		geminiFieldDef{"tokenCount", gkScalar, nil},
		geminiFieldDef{"safetyRatings", gkArray, safetyRatingsSchema},
		geminiFieldDef{"groundingMetadata", gkObject, groundingSchema},
		geminiFieldDef{"avgLogprobs", gkScalar, nil},
		geminiFieldDef{"citationMetadata", gkObject, compileGeminiSchema(
			geminiFieldDef{"citationSources", gkArray, compileGeminiSchema(
				geminiFieldDef{"startIndex", gkScalar, nil},
				geminiFieldDef{"endIndex", gkScalar, nil},
				geminiFieldDef{"uri", gkScalar, nil},
				geminiFieldDef{"license", gkScalar, nil},
				geminiFieldDef{"publicationDate", gkObject, compileGeminiScalarFields("year", "month", "day")},
			)},
		)},
		geminiFieldDef{"urlContextMetadata", gkObject, compileGeminiSchema(
			geminiFieldDef{"urlMetadata", gkArray, compileGeminiScalarFields("retrievedUrl", "urlRetrievalStatus")},
		)},
		geminiFieldDef{"logprobsResult", gkObject, compileGeminiSchema(
			geminiFieldDef{"topCandidates", gkArray, compileGeminiSchema(
				geminiFieldDef{"candidates", gkArray, logprobCandSchema},
			)},
			geminiFieldDef{"chosenCandidates", gkArray, logprobCandSchema},
			geminiFieldDef{"logProbabilitySum", gkScalar, nil},
		)},
	)
	promptFeedbackSchema := compileGeminiSchema(
		geminiFieldDef{"blockReason", gkBlockReason, nil},
		geminiFieldDef{"safetyRatings", gkArray, safetyRatingsSchema},
	)
	compiledGeminiResponseNoUsage = compileGeminiSchema(
		geminiFieldDef{"candidates", gkArray, candidateSchema},
		geminiFieldDef{"promptFeedback", gkObject, promptFeedbackSchema},
		geminiFieldDef{"modelVersion", gkScalar, nil},
		geminiFieldDef{"responseId", gkScalar, nil},
	)
	compiledGeminiResponseWithUse = compileGeminiSchema(
		geminiFieldDef{"candidates", gkArray, candidateSchema},
		geminiFieldDef{"promptFeedback", gkObject, promptFeedbackSchema},
		geminiFieldDef{"modelVersion", gkScalar, nil},
		geminiFieldDef{"responseId", gkScalar, nil},
		geminiFieldDef{"usageMetadata", gkObject, compiledGeminiUsageSchema},
	)
	embeddingItemSchema := compileGeminiSchema(geminiFieldDef{"values", gkKeep, nil})
	compiledGeminiEmbeddingSchema = compileGeminiSchema(
		geminiFieldDef{"embedding", gkObject, embeddingItemSchema},
		geminiFieldDef{"embeddings", gkArray, embeddingItemSchema},
	)
	cachedDetailSchema := compileGeminiSchema(geminiFieldDef{"cached_tokens", gkKeep, nil})
	reasoningDetailSchema := compileGeminiSchema(geminiFieldDef{"reasoning_tokens", gkKeep, nil})
	compiledGeminiPublicUsage = compileGeminiSchema(
		geminiFieldDef{"prompt_tokens", gkKeep, nil},
		geminiFieldDef{"completion_tokens", gkKeep, nil},
		geminiFieldDef{"total_tokens", gkKeep, nil},
		geminiFieldDef{"input_tokens", gkKeep, nil},
		geminiFieldDef{"output_tokens", gkKeep, nil},
		geminiFieldDef{"prompt_tokens_details", gkObject, cachedDetailSchema},
		geminiFieldDef{"input_tokens_details", gkObject, cachedDetailSchema},
		geminiFieldDef{"completion_tokens_details", gkObject, reasoningDetailSchema},
		geminiFieldDef{"output_tokens_details", gkObject, reasoningDetailSchema},
	)
	compiledGeminiPublicClaude = compileGeminiScalarFields("input_tokens", "output_tokens", "cache_read_input_tokens", "cache_creation_input_tokens")

	geminiAliasProtocolKeySet = make(map[string]bool, 64)
	for k := range geminiPartKeys {
		geminiAliasProtocolKeySet[k] = true
	}
	for k := range geminiCandidateKeys {
		geminiAliasProtocolKeySet[k] = true
	}
	for k := range geminiUsageKeys {
		geminiAliasProtocolKeySet[k] = true
	}
	for _, k := range []string{
		"usageMetadata", "promptFeedback", "blockReason", "modelVersion", "responseId",
		"mimeType", "fileUri", "partialArgs", "willContinue", "jsonPath", "numberValue",
		"boolValue", "stringValue", "nullValue", "webSearchQueries", "imageSearchQueries",
		"promptTokensDetails", "candidatesTokensDetails", "toolUsePromptTokensDetails", "tokenCount",
	} {
		geminiAliasProtocolKeySet[k] = true
	}
}

func appendGeminiValueV(dst, b []byte, vStart int, f compiledGeminiField) ([]byte, int) {
	if vStart >= len(b) {
		return dst, -1
	}
	c := b[vStart]
	switch f.kind {
	case gkScalar:
		end := helper.ValidJSONValueEnd(b, vStart)
		if end < 0 {
			return dst, -1
		}
		if c == '{' || c == '[' {
			return append(dst, "null"...), end
		}
		return append(dst, b[vStart:end]...), end
	case gkKeep:
		end := helper.ValidJSONValueEnd(b, vStart)
		if end < 0 {
			return dst, -1
		}
		return append(dst, b[vStart:end]...), end
	case gkScalars:
		if c != '[' {
			end := helper.ValidJSONValueEnd(b, vStart)
			if end < 0 {
				return dst, -1
			}
			return append(dst, "[]"...), end
		}
		p := helper.SkipJSONWS(b, vStart+1)
		if p >= len(b) {
			return dst, -1
		}
		if b[p] == ']' {
			return append(dst, b[vStart:p+1]...), p + 1
		}
		allScalar := true
		for {
			if b[p] == '{' || b[p] == '[' {
				allScalar = false
			}
			eEnd := helper.ValidJSONValueEnd(b, p)
			if eEnd < 0 {
				return dst, -1
			}
			p = helper.SkipJSONWS(b, eEnd)
			if p >= len(b) {
				return dst, -1
			}
			if b[p] == ',' {
				p = helper.SkipJSONWS(b, p+1)
				if p >= len(b) {
					return dst, -1
				}
				continue
			}
			if b[p] == ']' {
				if allScalar {
					return append(dst, b[vStart:p+1]...), p + 1
				}
				return append(dst, "[]"...), p + 1
			}
			return dst, -1
		}
	case gkBlockReason:
		if c == '"' {
			end, hasEsc := helper.ValidJSONStringEnd(b, vStart)
			if end < 0 {
				return dst, -1
			}
			val := helper.JSONStringValue(b, vStart, end, hasEsc)
			return appendQuotedBlockReason(dst, val), end
		}
		end := helper.ValidJSONValueEnd(b, vStart)
		if end < 0 {
			return dst, -1
		}
		return append(dst, `"OTHER"`...), end
	case gkObject:
		if c != '{' {
			end := helper.ValidJSONValueEnd(b, vStart)
			if end < 0 {
				return dst, -1
			}
			return append(dst, "{}"...), end
		}
		return appendGeminiObjectV(dst, b, vStart, f.child)
	case gkArray:
		if c != '[' {
			end := helper.ValidJSONValueEnd(b, vStart)
			if end < 0 {
				return dst, -1
			}
			return append(dst, "[]"...), end
		}
		return appendGeminiArrayV(dst, b, vStart, f.child)
	}
	return dst, -1
}

func appendQuotedBlockReason(dst []byte, reason string) []byte {
	switch reason {
	case "BLOCK_REASON_UNSPECIFIED":
		return append(dst, `"BLOCK_REASON_UNSPECIFIED"`...)
	case "SAFETY":
		return append(dst, `"SAFETY"`...)
	case "OTHER":
		return append(dst, `"OTHER"`...)
	case "BLOCKLIST":
		return append(dst, `"BLOCKLIST"`...)
	case "PROHIBITED_CONTENT":
		return append(dst, `"PROHIBITED_CONTENT"`...)
	case "IMAGE_SAFETY":
		return append(dst, `"IMAGE_SAFETY"`...)
	default:
		return append(dst, `"OTHER"`...)
	}
}

func appendGeminiObjectV(dst, b []byte, objStart int, schema *compiledGeminiSchema) ([]byte, int) {
	if objStart >= len(b) || b[objStart] != '{' {
		return dst, -1
	}
	p := helper.SkipJSONWS(b, objStart+1)
	if p >= len(b) {
		return dst, -1
	}
	dst = append(dst, '{')
	if b[p] == '}' {
		return append(dst, '}'), p + 1
	}
	begin := len(dst)
	var seen uint64
	for {
		if b[p] != '"' {
			return dst, -1
		}
		kStart := p
		kEnd, kEsc := helper.ValidJSONStringEnd(b, p)
		if kEnd < 0 {
			return dst, -1
		}
		p = helper.SkipJSONWS(b, kEnd)
		if p >= len(b) || b[p] != ':' {
			return dst, -1
		}
		vStart := helper.SkipJSONWS(b, p+1)
		if vStart >= len(b) {
			return dst, -1
		}
		name := helper.JSONStringValue(b, kStart, kEnd, kEsc)
		f, ok := schema.fields[name]
		if !ok && strings.IndexByte(name, '_') >= 0 {
			var camelBuf [64]byte
			if camel, changed := geminiCamelCaseBuf(name, camelBuf[:0]); changed {
				f, ok = schema.fields[camel]
			}
		}
		var vEnd int
		if !ok || seen&f.bit != 0 {
			vEnd = helper.ValidJSONValueEnd(b, vStart)
			if vEnd < 0 {
				return dst, -1
			}
		} else {
			seen |= f.bit
			if len(dst) > begin {
				dst = append(dst, ',')
			}
			dst = append(dst, f.quotedName...)
			dst = append(dst, ':')
			dst, vEnd = appendGeminiValueV(dst, b, vStart, f)
			if vEnd < 0 {
				return dst, -1
			}
		}
		p = helper.SkipJSONWS(b, vEnd)
		if p >= len(b) {
			return dst, -1
		}
		if b[p] == ',' {
			p = helper.SkipJSONWS(b, p+1)
			if p >= len(b) {
				return dst, -1
			}
			continue
		}
		if b[p] == '}' {
			return append(dst, '}'), p + 1
		}
		return dst, -1
	}
}

func appendGeminiArrayV(dst, b []byte, arrStart int, itemSchema *compiledGeminiSchema) ([]byte, int) {
	p := helper.SkipJSONWS(b, arrStart+1)
	if p >= len(b) {
		return dst, -1
	}
	dst = append(dst, '[')
	if b[p] == ']' {
		return append(dst, ']'), p + 1
	}
	n := 0
	for {
		var eEnd int
		if b[p] == '{' {
			if n > 0 {
				dst = append(dst, ',')
			}
			dst, eEnd = appendGeminiObjectV(dst, b, p, itemSchema)
			if eEnd < 0 {
				return dst, -1
			}
			n++
		} else {
			eEnd = helper.ValidJSONValueEnd(b, p)
			if eEnd < 0 {
				return dst, -1
			}
		}
		p = helper.SkipJSONWS(b, eEnd)
		if p >= len(b) {
			return dst, -1
		}
		if b[p] == ',' {
			p = helper.SkipJSONWS(b, p+1)
			if p >= len(b) {
				return dst, -1
			}
			continue
		}
		if b[p] == ']' {
			return append(dst, ']'), p + 1
		}
		return dst, -1
	}
}

// sanitizeNativeGeminiBody returns the public form of one native Gemini JSON
// document (a generateContent body). Anything that is not a JSON object is
// returned unchanged; callers parse it before this point.
func sanitizeNativeGeminiBody(data []byte) []byte {
	return sanitizeNativeGemini(data, true)
}

func sanitizeNativeGemini(data []byte, withUsage bool) []byte {
	rootStart := helper.SkipJSONWS(data, 0)
	if rootStart >= len(data) || data[rootStart] != '{' {
		return data
	}
	schema := compiledGeminiResponseNoUsage
	if withUsage {
		schema = compiledGeminiResponseWithUse
	}
	out := make([]byte, 0, len(data))
	out, end := appendGeminiObjectV(out, data, rootStart, schema)
	if end < 0 || helper.SkipJSONWS(data, end) != len(data) {
		return data
	}
	return out
}

var geminiEmbeddingItemKeys = map[string]jsonFilter{
	"values": keep,
}

var geminiEmbeddingKeys = map[string]jsonFilter{
	"embedding":  func(raw string) string { return filterObject(raw, geminiEmbeddingItemKeys) },
	"embeddings": func(raw string) string { return filterArray(raw, geminiEmbeddingItemKeys) },
}

func sanitizeNativeGeminiEmbeddingBody(data []byte) []byte {
	rootStart := helper.SkipJSONWS(data, 0)
	if rootStart >= len(data) || data[rootStart] != '{' {
		return data
	}
	out := make([]byte, 0, len(data))
	out, end := appendGeminiObjectV(out, data, rootStart, compiledGeminiEmbeddingSchema)
	if end < 0 || helper.SkipJSONWS(data, end) != len(data) {
		return data
	}
	return out
}

// publicBlockReasons are Google's documented BlockReason values; anything else
// the upstream puts there is free text and is reported as OTHER.
var publicBlockReasons = map[string]bool{
	"BLOCK_REASON_UNSPECIFIED": true, "SAFETY": true, "OTHER": true, "BLOCKLIST": true,
	"PROHIBITED_CONTENT": true, "IMAGE_SAFETY": true,
}

func publicBlockReason(reason string) string {
	if publicBlockReasons[reason] {
		return reason
	}
	return "OTHER"
}

func invalidGeminiResponse(message string) *types.NewAPIError {
	err := types.NewOpenAIError(errors.New(message), types.ErrorCodeBadResponseBody, http.StatusBadGateway)
	err.MarkUpstream()
	return err
}

func geminiEmbeddingError(data []byte, batch bool) *types.NewAPIError {
	if err := geminiEnvelopeError(data); err != nil {
		return err
	}
	single := gjson.GetBytes(data, "embedding")
	array := gjson.GetBytes(data, "embeddings")
	if (batch && single.Exists()) || (!batch && array.Exists()) {
		return invalidGeminiResponse("unexpected embedding response shape")
	}
	items := []gjson.Result{single}
	if batch {
		if !array.IsArray() {
			return invalidGeminiResponse("missing embeddings array")
		}
		items = array.Array()
		if len(items) == 0 {
			return invalidGeminiResponse("empty embeddings array")
		}
	}
	for _, item := range items {
		values := item.Get("values")
		if !item.IsObject() || !values.IsArray() || len(values.Array()) == 0 {
			return invalidGeminiResponse("invalid embedding item")
		}
		for _, value := range values.Array() {
			if value.Type != gjson.Number {
				return invalidGeminiResponse("invalid embedding value")
			}
		}
	}
	return nil
}

// geminiEnvelopeError turns an error object inside a 2xx Gemini body (or a
// stream frame) into an upstream error, so it leaves through the neutral
// customer error (service.PublicUpstreamError) instead of being copied out.
// The original text stays in the error for the admin log.
func geminiEnvelopeError(data []byte) *types.NewAPIError {
	_, err := prepareGeminiDocument(data)
	return err
}

func geminiEqualLower(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if ca >= 0x80 || cb >= 0x80 {
			return strings.ToLower(a) == strings.ToLower(b)
		}
		if ca >= 'A' && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if cb >= 'A' && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}

type geminiAliasEdit struct {
	from int
	to   int
	name string
}

type geminiPrepState struct {
	edits    []geminiAliasEdit
	errStart int
	errEnd   int
	hasErr   bool
}

func validateAndCheckGeminiValue(b []byte, p int, parent string, depth int, recordAlias bool, st *geminiPrepState) (int, bool) {
	if p >= len(b) {
		return -1, false
	}
	switch b[p] {
	case '{':
		if depth > 128 {
			return -1, true
		}
		return validateAndCheckGeminiObject(b, p, parent, depth, recordAlias, st)
	case '[':
		if depth > 128 {
			return -1, true
		}
		return validateAndCheckGeminiArray(b, p, depth, recordAlias, st)
	default:
		end := helper.ValidJSONValueEnd(b, p)
		return end, false
	}
}

func validateAndCheckGeminiObject(b []byte, objStart int, parent string, depth int, recordAlias bool, st *geminiPrepState) (int, bool) {
	p := helper.SkipJSONWS(b, objStart+1)
	if p >= len(b) {
		return -1, false
	}
	if b[p] == '}' {
		return p + 1, false
	}
	var seenArr [16]string
	seenN := 0
	var seenMap map[string]struct{}

	for {
		if b[p] != '"' {
			return -1, false
		}
		kStart := p
		kEnd, kEsc := helper.ValidJSONStringEnd(b, p)
		if kEnd < 0 {
			return -1, false
		}
		p = helper.SkipJSONWS(b, kEnd)
		if p >= len(b) || b[p] != ':' {
			return -1, false
		}
		vStart := helper.SkipJSONWS(b, p+1)
		if vStart >= len(b) {
			return -1, false
		}

		rawKey := helper.JSONStringValue(b, kStart, kEnd, kEsc)
		name := rawKey
		if strings.IndexByte(rawKey, '_') >= 0 {
			name = geminiCamelCase(rawKey)
		}

		if seenMap != nil {
			low := strings.ToLower(name)
			if _, dup := seenMap[low]; dup {
				return -1, true
			}
			seenMap[low] = struct{}{}
		} else {
			for i := 0; i < seenN; i++ {
				if geminiEqualLower(seenArr[i], name) {
					return -1, true
				}
			}
			if seenN < len(seenArr) {
				seenArr[seenN] = name
				seenN++
			} else {
				seenMap = make(map[string]struct{}, 32)
				for i := 0; i < seenN; i++ {
					seenMap[strings.ToLower(seenArr[i])] = struct{}{}
				}
				seenMap[strings.ToLower(name)] = struct{}{}
			}
		}

		var vEnd int
		if (parent == "functionCall" && name == "args") || (parent == "functionResponse" && name == "response") {
			vEnd = helper.ValidJSONValueEnd(b, vStart)
			if vEnd < 0 {
				return -1, false
			}
		} else {
			if recordAlias && rawKey != name && geminiAliasProtocolKeySet[name] {
				st.edits = append(st.edits, geminiAliasEdit{from: kStart, to: kEnd, name: name})
			}
			childAlias := recordAlias && rawKey != "billing_usage"
			var amb bool
			vEnd, amb = validateAndCheckGeminiValue(b, vStart, name, depth+1, childAlias, st)
			if vEnd < 0 || amb {
				return -1, amb
			}
		}

		if depth == 0 && !st.hasErr && rawKey == "error" {
			st.hasErr = true
			st.errStart = vStart
			st.errEnd = vEnd
		}

		p = helper.SkipJSONWS(b, vEnd)
		if p >= len(b) {
			return -1, false
		}
		if b[p] == ',' {
			p = helper.SkipJSONWS(b, p+1)
			if p >= len(b) {
				return -1, false
			}
			continue
		}
		if b[p] == '}' {
			return p + 1, false
		}
		return -1, false
	}
}

func validateAndCheckGeminiArray(b []byte, arrStart int, depth int, recordAlias bool, st *geminiPrepState) (int, bool) {
	p := helper.SkipJSONWS(b, arrStart+1)
	if p >= len(b) {
		return -1, false
	}
	if b[p] == ']' {
		return p + 1, false
	}
	for {
		eEnd, amb := validateAndCheckGeminiValue(b, p, "", depth+1, recordAlias, st)
		if eEnd < 0 || amb {
			return -1, amb
		}
		p = helper.SkipJSONWS(b, eEnd)
		if p >= len(b) {
			return -1, false
		}
		if b[p] == ',' {
			p = helper.SkipJSONWS(b, p+1)
			if p >= len(b) {
				return -1, false
			}
			continue
		}
		if b[p] == ']' {
			return p + 1, false
		}
		return -1, false
	}
}

// Normalize only protocol keys before both accounting and conversion. Copy spans
// of the original document so tool arguments, binary data and billing snapshots
// retain their original encoding. Ordinary camel-case frames need no copy.
func prepareGeminiDocument(data []byte) ([]byte, *types.NewAPIError) {
	rootStart := helper.SkipJSONWS(data, 0)
	if rootStart >= len(data) || data[rootStart] != '{' {
		return nil, invalidGeminiResponse("invalid or ambiguous Gemini response document")
	}
	var st geminiPrepState
	end, amb := validateAndCheckGeminiObject(data, rootStart, "", 0, true, &st)
	if amb || end < 0 || helper.SkipJSONWS(data, end) != len(data) {
		return nil, invalidGeminiResponse("invalid or ambiguous Gemini response document")
	}
	if !st.hasErr || helper.IsJSONNull(data, st.errStart, st.errEnd) {
		if len(st.edits) > 0 {
			var out []byte
			out = make([]byte, 0, len(data))
			pos := 0
			for _, e := range st.edits {
				out = append(out, data[pos:e.from]...)
				out = strconv.AppendQuote(out, e.name)
				pos = e.to
			}
			out = append(out, data[pos:]...)
			return out, nil
		}
		return data, nil
	}
	e := gjson.ParseBytes(data[st.errStart:st.errEnd])
	status := int(e.Get("code").Int())
	if status < 400 || status > 599 {
		status = http.StatusBadGateway
	}
	msg := e.Get("message").String()
	if msg == "" {
		msg = e.Raw
	}
	apiErr := types.WithOpenAIError(types.OpenAIError{
		Message: "upstream error in response body: " + msg,
		Type:    "upstream_error",
		Code:    "gemini_upstream_error",
	}, status)
	apiErr.MarkUpstream()
	return nil, apiErr
}

// publicGeminiUsage is the usage a customer sees on converted (chat /
// responses) replies: totals only, no billing_usage and no per-modality
// details, which come from a different count than the totals.
func publicGeminiUsage(u dto.Usage) dto.Usage {
	out := u
	out.BillingUsage = nil
	out.UsageSemantic = ""
	out.UsageSource = ""
	out.PromptTokensDetails = dto.InputTokenDetails{CachedTokens: u.PromptTokensDetails.CachedTokens}
	out.InputTokensDetails = nil
	if u.InputTokensDetails != nil {
		out.InputTokensDetails = &dto.InputTokenDetails{CachedTokens: u.InputTokensDetails.CachedTokens}
	}
	out.CompletionTokenDetails = dto.OutputTokenDetails{ReasoningTokens: u.CompletionTokenDetails.ReasoningTokens}
	if u.OutputTokensDetails != nil {
		out.OutputTokensDetails = &dto.OutputTokenDetails{ReasoningTokens: u.OutputTokensDetails.ReasoningTokens}
	}
	return out
}

func publicGeminiUsagePtr(u *dto.Usage) *dto.Usage {
	if u == nil {
		return nil
	}
	p := publicGeminiUsage(*u)
	return &p
}

var publicCachedDetailKeys = map[string]jsonFilter{"cached_tokens": keep}
var publicReasoningDetailKeys = map[string]jsonFilter{"reasoning_tokens": keep}

// publicUsageKeys is the OpenAI-shaped usage a customer may see on converted
// Gemini replies (chat and responses).
var publicUsageKeys = map[string]jsonFilter{
	"prompt_tokens": keep, "completion_tokens": keep, "total_tokens": keep,
	"input_tokens": keep, "output_tokens": keep,
	"prompt_tokens_details":     func(raw string) string { return filterObject(raw, publicCachedDetailKeys) },
	"input_tokens_details":      func(raw string) string { return filterObject(raw, publicCachedDetailKeys) },
	"completion_tokens_details": func(raw string) string { return filterObject(raw, publicReasoningDetailKeys) },
	"output_tokens_details":     func(raw string) string { return filterObject(raw, publicReasoningDetailKeys) },
}

// scrubUsageAt replaces the usage object at path with its public form.
func scrubUsageAt(data []byte, path string) []byte {
	u := gjson.GetBytes(data, path)
	if !u.IsObject() {
		return data
	}
	if out, err := sjson.SetRawBytes(data, path, []byte(filterObject(u.Raw, publicUsageKeys))); err == nil {
		return out
	}
	return data
}

// publicStreamFailureMessage is what a customer sees when a converted stream
// fails after it started. Upstream errors get the same neutral text as the
// non-stream exits; anything else gets the generic unavailable text.
func publicStreamFailureMessage(c *gin.Context, err error) string {
	var apiErr *types.NewAPIError
	if errors.As(err, &apiErr) && apiErr != nil {
		return service.PublicUpstreamError(c, apiErr).Error()
	}
	return i18n.T(c, i18n.MsgRelayUpstreamUnavailable)
}
