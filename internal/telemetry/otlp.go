package telemetry

import (
	"encoding/json"
	"math"
	"strconv"
	"time"

	"google.golang.org/protobuf/encoding/protowire"

	"github.com/EquentR/delens/internal/audit"
	"github.com/EquentR/delens/internal/domain"
)

const (
	scopeName    = "delens.audit.exporter"
	scopeVersion = "1.0.0"
	serviceName  = "delens-gateway"
)

type attrKind int

const (
	attrString attrKind = iota
	attrBool
	attrInt
	attrDouble
	attrStringArray
)

type attr struct {
	Key    string
	Kind   attrKind
	Str    string
	Bool   bool
	Int    int64
	Double float64
	Array  []string
}

func strAttr(k, v string) attr          { return attr{Key: k, Kind: attrString, Str: v} }
func boolAttr(k string, v bool) attr    { return attr{Key: k, Kind: attrBool, Bool: v} }
func intAttr(k string, v int64) attr    { return attr{Key: k, Kind: attrInt, Int: v} }
func arrAttr(k string, v []string) attr { return attr{Key: k, Kind: attrStringArray, Array: v} }

type spanData struct {
	TraceID      [16]byte
	TraceIDHex   string
	SpanID       [8]byte
	SpanIDHex    string
	ParentSpanID [8]byte
	ParentHex    string
	Name         string
	Kind         int32
	StartNano    uint64
	EndNano      uint64
	Attrs        []attr
	StatusCode   int32
	StatusMsg    string
}

type logData struct {
	TimeNano    uint64
	TraceID     [16]byte
	TraceIDHex  string
	SpanID      [8]byte
	SpanIDHex   string
	SeverityNum int32
	SeverityTxt string
	Body        string
	Attrs       []attr
}

// LangfuseScore 对应 POST /api/public/scores 请求体。
type LangfuseScore struct {
	TraceID       string  `json:"traceId"`
	ObservationID string  `json:"observationId,omitempty"`
	Name          string  `json:"name"`
	Value         float64 `json:"value"`
	DataType      string  `json:"dataType"`
}

// BuildLangfuseScores 把一条记录中的 QuestionResults 转为 Langfuse Score 列表。
func BuildLangfuseScores(item PreparedItem) []LangfuseScore {
	results := item.Envelope.Event.QuestionResults
	if len(results) == 0 {
		return nil
	}
	obsID := item.RootSpanIDHex
	if item.Envelope.UpstreamCalled && item.UpstreamSpanIDHex != "" {
		obsID = item.UpstreamSpanIDHex
	}
	out := make([]LangfuseScore, 0, len(results)*2)
	for _, q := range results {
		trigVal := 0.0
		if q.Triggered {
			trigVal = 1.0
		}
		out = append(out, LangfuseScore{
			TraceID:       item.TraceIDHex,
			ObservationID: obsID,
			Name:          "delens." + q.Code + ".triggered",
			Value:         trigVal,
			DataType:      "BOOLEAN",
		})
		switch q.Kind {
		case domain.KindBinary:
			if q.Probability != nil {
				out = append(out, LangfuseScore{
					TraceID:       item.TraceIDHex,
					ObservationID: obsID,
					Name:          "delens." + q.Code + ".probability",
					Value:         *q.Probability,
					DataType:      "NUMERIC",
				})
			}
		case domain.KindOrdinal:
			if q.Level != nil {
				out = append(out, LangfuseScore{
					TraceID:       item.TraceIDHex,
					ObservationID: obsID,
					Name:          "delens." + q.Code + ".level",
					Value:         float64(*q.Level),
					DataType:      "NUMERIC",
				})
			}
		case domain.KindCategorical:
			if q.OptionIndex != nil {
				out = append(out, LangfuseScore{
					TraceID:       item.TraceIDHex,
					ObservationID: obsID,
					Name:          "delens." + q.Code + ".option_index",
					Value:         float64(*q.OptionIndex),
					DataType:      "NUMERIC",
				})
			}
		}
	}
	return out
}

func buildSpans(items []PreparedItem, forLangfuse bool) []spanData {
	spans := make([]spanData, 0, len(items)*2)
	for _, item := range items {
		ev := item.Envelope.Event
		callStart, callEnd := normalizeWindow(item.Envelope.CallStart, item.Envelope.CallEnd, ev.CreatedAt, ev.LatencyMS)
		qrJSON := marshalQuestionResults(ev.QuestionResults)
		triggered := hasTriggered(ev.QuestionResults)

		statusCode := int32(1) // STATUS_CODE_OK
		statusMsg := ""
		if ev.Fallback || ev.RouteState == domain.RouteUpstreamFallback {
			statusCode = 2 // STATUS_CODE_ERROR
			statusMsg = string(ev.RouteReason)
		}

		rootAttrs := commonAuditAttrs(ev, qrJSON)
		if forLangfuse {
			rootAttrs = append(rootAttrs,
				strAttr("langfuse.observation.type", "span"),
				strAttr("langfuse.trace.name", "delens:"+string(ev.Protocol)+":"+string(ev.RouteState)),
				arrAttr("langfuse.trace.tags", []string{
					"protocol:" + string(ev.Protocol),
					"route:" + string(ev.RouteState),
					"tier:" + string(ev.RetentionTier),
					"triggered:" + strconv.FormatBool(triggered),
				}),
				strAttr("langfuse.trace.input", buildLangfuseTraceInput(item)),
				strAttr("langfuse.trace.output", buildLangfuseTraceOutput(item, qrJSON)),
			)
			if uid := langfuseUserID(ev); uid != "" {
				rootAttrs = append(rootAttrs, strAttr("langfuse.user.id", uid))
			}
			rootAttrs = append(rootAttrs, langfuseMetadataAttrs("langfuse.trace.metadata.", ev, qrJSON)...)
		} else if item.IncludePayloads {
			if item.CallerRequest != "" {
				rootAttrs = append(rootAttrs,
					strAttr("delens.caller.request", item.CallerRequest),
					boolAttr("delens.caller.request_truncated", item.CallerRequestTruncated),
				)
			}
			if item.CallerResponse != "" {
				rootAttrs = append(rootAttrs,
					strAttr("delens.caller.response", item.CallerResponse),
					boolAttr("delens.caller.response_truncated", item.CallerResponseTruncated),
				)
			}
		}

		spans = append(spans, spanData{
			TraceID:    item.TraceIDBytes,
			TraceIDHex: item.TraceIDHex,
			SpanID:     item.RootSpanIDBytes,
			SpanIDHex:  item.RootSpanIDHex,
			Name:       "delens.decision.audit",
			Kind:       2, // SPAN_KIND_SERVER
			StartNano:  toUnixNano(callStart),
			EndNano:    toUnixNano(callEnd),
			Attrs:      rootAttrs,
			StatusCode: statusCode,
			StatusMsg:  statusMsg,
		})

		if item.Envelope.UpstreamCalled {
			upStart, upEnd := normalizeWindow(item.Envelope.UpstreamStart, item.Envelope.UpstreamEnd, callEnd, ev.LatencyMS)
			childAttrs := []attr{
				strAttr("delens.upstream.model", ev.UpstreamModel),
				boolAttr("delens.fallback", ev.Fallback),
				intAttr("delens.caller_questions_forwarded", int64(ev.CallerQuestionsForwarded)),
				intAttr("delens.caller_questions_replaced", int64(ev.CallerQuestionsReplaced)),
				intAttr("delens.caller_questions_synthesized", int64(ev.CallerQuestionsSynthesized)),
			}
			if ev.UpstreamModel != "" {
				childAttrs = append(childAttrs, strAttr("gen_ai.request.model", ev.UpstreamModel))
			}
			if forLangfuse {
				childAttrs = append(childAttrs,
					strAttr("langfuse.observation.type", "generation"),
					strAttr("langfuse.observation.input", buildLangfuseUpstreamInput(item)),
					strAttr("langfuse.observation.output", buildLangfuseUpstreamOutput(item, qrJSON)),
				)
			} else if item.IncludePayloads {
				if item.UpstreamRequest != "" {
					childAttrs = append(childAttrs,
						strAttr("delens.upstream.request", item.UpstreamRequest),
						boolAttr("delens.upstream.request_truncated", item.UpstreamRequestTruncated),
					)
				}
				if item.UpstreamResponse != "" {
					childAttrs = append(childAttrs,
						strAttr("delens.upstream.response", item.UpstreamResponse),
						boolAttr("delens.upstream.response_truncated", item.UpstreamResponseTruncated),
					)
				}
			}

			spans = append(spans, spanData{
				TraceID:      item.TraceIDBytes,
				TraceIDHex:   item.TraceIDHex,
				SpanID:       item.UpstreamSpanIDBytes,
				SpanIDHex:    item.UpstreamSpanIDHex,
				ParentSpanID: item.RootSpanIDBytes,
				ParentHex:    item.RootSpanIDHex,
				Name:         "delens.upstream.decision",
				Kind:         3, // SPAN_KIND_CLIENT
				StartNano:    toUnixNano(upStart),
				EndNano:      toUnixNano(upEnd),
				Attrs:        childAttrs,
				StatusCode:   statusCode,
				StatusMsg:    statusMsg,
			})
		}
	}
	return spans
}

func buildLogs(items []PreparedItem) []logData {
	logs := make([]logData, 0, len(items))
	for _, item := range items {
		ev := item.Envelope.Event
		_, callEnd := normalizeWindow(item.Envelope.CallStart, item.Envelope.CallEnd, ev.CreatedAt, ev.LatencyMS)
		qrJSON := marshalQuestionResults(ev.QuestionResults)

		sevNum := int32(9) // SEVERITY_NUMBER_INFO
		sevTxt := "INFO"
		if ev.Fallback || ev.RouteState == domain.RouteUpstreamFallback {
			sevNum = 17 // SEVERITY_NUMBER_ERROR
			sevTxt = "ERROR"
		} else if audit.DeriveTier(ev) == audit.TierLong {
			sevNum = 13 // SEVERITY_NUMBER_WARN
			sevTxt = "WARN"
		}

		attrs := commonAuditAttrs(ev, qrJSON)
		if ev.UpstreamModel != "" {
			attrs = append(attrs, strAttr("gen_ai.request.model", ev.UpstreamModel))
		}
		if item.IncludePayloads {
			if item.CallerRequest != "" {
				attrs = append(attrs, strAttr("delens.caller.request", item.CallerRequest), boolAttr("delens.caller.request_truncated", item.CallerRequestTruncated))
			}
			if item.CallerResponse != "" {
				attrs = append(attrs, strAttr("delens.caller.response", item.CallerResponse), boolAttr("delens.caller.response_truncated", item.CallerResponseTruncated))
			}
			if item.UpstreamRequest != "" {
				attrs = append(attrs, strAttr("delens.upstream.request", item.UpstreamRequest), boolAttr("delens.upstream.request_truncated", item.UpstreamRequestTruncated))
			}
			if item.UpstreamResponse != "" {
				attrs = append(attrs, strAttr("delens.upstream.response", item.UpstreamResponse), boolAttr("delens.upstream.response_truncated", item.UpstreamResponseTruncated))
			}
		}

		bodyMap := map[string]any{
			"trace_id":         ev.TraceID,
			"protocol":         string(ev.Protocol),
			"route_state":      string(ev.RouteState),
			"route_reason":     string(ev.RouteReason),
			"retention_tier":   string(ev.RetentionTier),
			"matched_rules":    nonNilStrings(ev.MatchedRuleIDs),
			"category_codes":   nonNilStrings(ev.CategoryCodes),
			"question_results": ev.QuestionResults,
			"latency_ms":       ev.LatencyMS,
			"fallback":         ev.Fallback,
		}
		if item.IncludePayloads {
			if item.CallerRequest != "" {
				bodyMap["caller_request"] = rawOrString(item.CallerRequest)
			}
			if item.CallerResponse != "" {
				bodyMap["caller_response"] = rawOrString(item.CallerResponse)
			}
			if item.UpstreamRequest != "" {
				bodyMap["upstream_request"] = rawOrString(item.UpstreamRequest)
			}
			if item.UpstreamResponse != "" {
				bodyMap["upstream_response"] = rawOrString(item.UpstreamResponse)
			}
		}
		bodyBytes, _ := json.Marshal(bodyMap)

		logs = append(logs, logData{
			TimeNano:    toUnixNano(callEnd),
			TraceID:     item.TraceIDBytes,
			TraceIDHex:  item.TraceIDHex,
			SpanID:      item.RootSpanIDBytes,
			SpanIDHex:   item.RootSpanIDHex,
			SeverityNum: sevNum,
			SeverityTxt: sevTxt,
			Body:        string(bodyBytes),
			Attrs:       attrs,
		})
	}
	return logs
}

func commonAuditAttrs(ev audit.Event, qrJSON string) []attr {
	attrs := []attr{
		strAttr("delens.trace_id", ev.TraceID),
		strAttr("delens.protocol", string(ev.Protocol)),
		strAttr("delens.route_state", string(ev.RouteState)),
		strAttr("delens.route_reason", string(ev.RouteReason)),
		strAttr("delens.retention_tier", string(ev.RetentionTier)),
		boolAttr("delens.fallback", ev.Fallback),
		intAttr("delens.latency_ms", int64(ev.LatencyMS)),
		strAttr("delens.upstream_model", ev.UpstreamModel),
		strAttr("delens.api_key_name", ev.APIKeyName),
		arrAttr("delens.matched_rule_ids", nonNilStrings(ev.MatchedRuleIDs)),
		arrAttr("delens.matched_rule_patterns", nonNilStrings(ev.MatchedRulePatterns)),
		arrAttr("delens.category_codes", nonNilStrings(ev.CategoryCodes)),
		strAttr("delens.question_results", qrJSON),
		intAttr("delens.caller_questions_forwarded", int64(ev.CallerQuestionsForwarded)),
		intAttr("delens.caller_questions_replaced", int64(ev.CallerQuestionsReplaced)),
		intAttr("delens.caller_questions_synthesized", int64(ev.CallerQuestionsSynthesized)),
	}
	if ev.APIKeyID != nil {
		attrs = append(attrs, intAttr("delens.api_key_id", *ev.APIKeyID))
	}
	return attrs
}

func langfuseMetadataAttrs(prefix string, ev audit.Event, qrJSON string) []attr {
	ruleIDs, _ := json.Marshal(nonNilStrings(ev.MatchedRuleIDs))
	rulePatterns, _ := json.Marshal(nonNilStrings(ev.MatchedRulePatterns))
	cats, _ := json.Marshal(nonNilStrings(ev.CategoryCodes))
	attrs := []attr{
		strAttr(prefix+"trace_id", ev.TraceID),
		strAttr(prefix+"protocol", string(ev.Protocol)),
		strAttr(prefix+"route_state", string(ev.RouteState)),
		strAttr(prefix+"route_reason", string(ev.RouteReason)),
		strAttr(prefix+"retention_tier", string(ev.RetentionTier)),
		strAttr(prefix+"matched_rule_ids", string(ruleIDs)),
		strAttr(prefix+"matched_rule_patterns", string(rulePatterns)),
		strAttr(prefix+"category_codes", string(cats)),
		strAttr(prefix+"question_results", qrJSON),
		boolAttr(prefix+"fallback", ev.Fallback),
		intAttr(prefix+"caller_questions_forwarded", int64(ev.CallerQuestionsForwarded)),
		intAttr(prefix+"caller_questions_replaced", int64(ev.CallerQuestionsReplaced)),
		intAttr(prefix+"caller_questions_synthesized", int64(ev.CallerQuestionsSynthesized)),
	}
	if ev.APIKeyName != "" {
		attrs = append(attrs, strAttr(prefix+"api_key_name", ev.APIKeyName))
	}
	return attrs
}

func langfuseUserID(ev audit.Event) string {
	if ev.APIKeyName != "" {
		return "key:" + ev.APIKeyName
	}
	if ev.APIKeyID != nil {
		return "key:#" + strconv.FormatInt(*ev.APIKeyID, 10)
	}
	return ""
}

func buildLangfuseTraceInput(item PreparedItem) string {
	m := map[string]any{
		"protocol": string(item.Envelope.Event.Protocol),
	}
	if item.IncludePayloads && item.CallerRequest != "" {
		m["caller_request"] = rawOrString(item.CallerRequest)
		if item.CallerRequestTruncated {
			m["caller_request_truncated"] = true
		}
	}
	b, _ := json.Marshal(m)
	return string(b)
}

func buildLangfuseTraceOutput(item PreparedItem, qrJSON string) string {
	ev := item.Envelope.Event
	m := map[string]any{
		"route_state":      string(ev.RouteState),
		"route_reason":     string(ev.RouteReason),
		"matched_rule_ids": nonNilStrings(ev.MatchedRuleIDs),
		"question_results": json.RawMessage(qrJSON),
	}
	if item.IncludePayloads && item.CallerResponse != "" {
		m["caller_response"] = rawOrString(item.CallerResponse)
		if item.CallerResponseTruncated {
			m["caller_response_truncated"] = true
		}
	}
	b, _ := json.Marshal(m)
	return string(b)
}

func buildLangfuseUpstreamInput(item PreparedItem) string {
	ev := item.Envelope.Event
	m := map[string]any{
		"caller_questions_forwarded":   ev.CallerQuestionsForwarded,
		"caller_questions_replaced":    ev.CallerQuestionsReplaced,
		"caller_questions_synthesized": ev.CallerQuestionsSynthesized,
	}
	if item.IncludePayloads && item.UpstreamRequest != "" {
		m["upstream_request"] = rawOrString(item.UpstreamRequest)
		if item.UpstreamRequestTruncated {
			m["upstream_request_truncated"] = true
		}
	}
	b, _ := json.Marshal(m)
	return string(b)
}

func buildLangfuseUpstreamOutput(item PreparedItem, qrJSON string) string {
	ev := item.Envelope.Event
	m := map[string]any{
		"fallback":         ev.Fallback,
		"question_results": json.RawMessage(qrJSON),
	}
	if item.IncludePayloads && item.UpstreamResponse != "" {
		m["upstream_response"] = rawOrString(item.UpstreamResponse)
		if item.UpstreamResponseTruncated {
			m["upstream_response_truncated"] = true
		}
	}
	b, _ := json.Marshal(m)
	return string(b)
}

func rawOrString(s string) any {
	b := []byte(s)
	if json.Valid(b) {
		return json.RawMessage(b)
	}
	return s
}

func marshalQuestionResults(qr []audit.QuestionResult) string {
	if qr == nil {
		return "[]"
	}
	b, err := json.Marshal(qr)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func hasTriggered(qr []audit.QuestionResult) bool {
	for _, q := range qr {
		if q.Triggered {
			return true
		}
	}
	return false
}

func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func normalizeWindow(start, end, fallbackEnd time.Time, latencyMS int) (time.Time, time.Time) {
	if end.IsZero() {
		end = fallbackEnd
	}
	if end.IsZero() {
		end = time.Now().UTC()
	}
	if start.IsZero() || start.After(end) {
		dur := time.Duration(latencyMS) * time.Millisecond
		if dur < 0 {
			dur = 0
		}
		start = end.Add(-dur)
	}
	return start, end
}

func toUnixNano(t time.Time) uint64 {
	n := t.UnixNano()
	if n < 0 {
		return 0
	}
	return uint64(n)
}

// --- OTLP JSON 编码 ---

// MarshalTracesJSON 把批处理条目编码为 OTLP/HTTP JSON ExportTraceServiceRequest。
func MarshalTracesJSON(items []PreparedItem, forLangfuse bool) ([]byte, error) {
	spans := buildSpans(items, forLangfuse)
	jsonSpans := make([]map[string]any, 0, len(spans))
	for _, s := range spans {
		sp := map[string]any{
			"traceId":           s.TraceIDHex,
			"spanId":            s.SpanIDHex,
			"name":              s.Name,
			"kind":              s.Kind,
			"startTimeUnixNano": strconv.FormatUint(s.StartNano, 10),
			"endTimeUnixNano":   strconv.FormatUint(s.EndNano, 10),
			"attributes":        attrsToJSON(s.Attrs),
			"status": map[string]any{
				"code":    s.StatusCode,
				"message": s.StatusMsg,
			},
		}
		if s.ParentHex != "" {
			sp["parentSpanId"] = s.ParentHex
		}
		jsonSpans = append(jsonSpans, sp)
	}
	payload := map[string]any{
		"resourceSpans": []map[string]any{
			{
				"resource": map[string]any{
					"attributes": attrsToJSON([]attr{strAttr("service.name", serviceName)}),
				},
				"scopeSpans": []map[string]any{
					{
						"scope": map[string]any{"name": scopeName, "version": scopeVersion},
						"spans": jsonSpans,
					},
				},
			},
		},
	}
	return json.Marshal(payload)
}

// MarshalLogsJSON 把批处理条目编码为 OTLP/HTTP JSON ExportLogsServiceRequest。
func MarshalLogsJSON(items []PreparedItem) ([]byte, error) {
	logs := buildLogs(items)
	jsonLogs := make([]map[string]any, 0, len(logs))
	for _, l := range logs {
		jsonLogs = append(jsonLogs, map[string]any{
			"timeUnixNano":         strconv.FormatUint(l.TimeNano, 10),
			"observedTimeUnixNano": strconv.FormatUint(l.TimeNano, 10),
			"severityNumber":       l.SeverityNum,
			"severityText":         l.SeverityTxt,
			"body":                 map[string]any{"stringValue": l.Body},
			"attributes":           attrsToJSON(l.Attrs),
			"traceId":              l.TraceIDHex,
			"spanId":               l.SpanIDHex,
		})
	}
	payload := map[string]any{
		"resourceLogs": []map[string]any{
			{
				"resource": map[string]any{
					"attributes": attrsToJSON([]attr{strAttr("service.name", serviceName)}),
				},
				"scopeLogs": []map[string]any{
					{
						"scope":      map[string]any{"name": scopeName, "version": scopeVersion},
						"logRecords": jsonLogs,
					},
				},
			},
		},
	}
	return json.Marshal(payload)
}

func attrsToJSON(attrs []attr) []map[string]any {
	out := make([]map[string]any, 0, len(attrs))
	for _, a := range attrs {
		out = append(out, map[string]any{
			"key":   a.Key,
			"value": attrValToJSON(a),
		})
	}
	return out
}

func attrValToJSON(a attr) map[string]any {
	switch a.Kind {
	case attrBool:
		return map[string]any{"boolValue": a.Bool}
	case attrInt:
		return map[string]any{"intValue": strconv.FormatInt(a.Int, 10)}
	case attrDouble:
		return map[string]any{"doubleValue": a.Double}
	case attrStringArray:
		vals := make([]map[string]any, 0, len(a.Array))
		for _, s := range a.Array {
			vals = append(vals, map[string]any{"stringValue": s})
		}
		return map[string]any{"arrayValue": map[string]any{"values": vals}}
	default:
		return map[string]any{"stringValue": a.Str}
	}
}

// --- OTLP Protobuf 线格式编码 ---

// MarshalTracesProtobuf 把批处理条目编码为 OTLP ExportTraceServiceRequest 二进制 Protobuf。
func MarshalTracesProtobuf(items []PreparedItem, forLangfuse bool) ([]byte, error) {
	spans := buildSpans(items, forLangfuse)
	var scopeSpans []byte
	scopeSpans = appendBytesField(scopeSpans, 1, encodeScope())
	for _, s := range spans {
		scopeSpans = appendBytesField(scopeSpans, 2, encodeSpan(s))
	}
	var resSpans []byte
	resSpans = appendBytesField(resSpans, 1, encodeResource())
	resSpans = appendBytesField(resSpans, 2, scopeSpans)

	var req []byte
	req = appendBytesField(req, 1, resSpans)
	return req, nil
}

// MarshalLogsProtobuf 把批处理条目编码为 OTLP ExportLogsServiceRequest 二进制 Protobuf。
func MarshalLogsProtobuf(items []PreparedItem) ([]byte, error) {
	logs := buildLogs(items)
	var scopeLogs []byte
	scopeLogs = appendBytesField(scopeLogs, 1, encodeScope())
	for _, l := range logs {
		scopeLogs = appendBytesField(scopeLogs, 2, encodeLogRecord(l))
	}
	var resLogs []byte
	resLogs = appendBytesField(resLogs, 1, encodeResource())
	resLogs = appendBytesField(resLogs, 2, scopeLogs)

	var req []byte
	req = appendBytesField(req, 1, resLogs)
	return req, nil
}

func encodeResource() []byte {
	var b []byte
	b = appendBytesField(b, 1, encodeKeyValue(strAttr("service.name", serviceName)))
	return b
}

func encodeScope() []byte {
	var b []byte
	b = appendStringField(b, 1, scopeName)
	b = appendStringField(b, 2, scopeVersion)
	return b
}

func encodeSpan(s spanData) []byte {
	var b []byte
	b = appendBytesField(b, 1, s.TraceID[:])
	b = appendBytesField(b, 2, s.SpanID[:])
	if s.ParentHex != "" {
		b = appendBytesField(b, 4, s.ParentSpanID[:])
	}
	b = appendStringField(b, 5, s.Name)
	b = appendVarintField(b, 6, uint64(s.Kind))
	b = appendFixed64Field(b, 7, s.StartNano)
	b = appendFixed64Field(b, 8, s.EndNano)
	for _, a := range s.Attrs {
		b = appendBytesField(b, 9, encodeKeyValue(a))
	}
	var status []byte
	if s.StatusMsg != "" {
		status = appendStringField(status, 2, s.StatusMsg)
	}
	status = appendVarintField(status, 3, uint64(s.StatusCode))
	b = appendBytesField(b, 15, status)
	return b
}

func encodeLogRecord(l logData) []byte {
	var b []byte
	b = appendFixed64Field(b, 1, l.TimeNano)
	b = appendVarintField(b, 2, uint64(l.SeverityNum))
	b = appendStringField(b, 3, l.SeverityTxt)
	b = appendBytesField(b, 5, encodeAnyString(l.Body))
	for _, a := range l.Attrs {
		b = appendBytesField(b, 6, encodeKeyValue(a))
	}
	b = appendBytesField(b, 9, l.TraceID[:])
	b = appendBytesField(b, 10, l.SpanID[:])
	b = appendFixed64Field(b, 11, l.TimeNano)
	return b
}

func encodeKeyValue(a attr) []byte {
	var b []byte
	b = appendStringField(b, 1, a.Key)
	b = appendBytesField(b, 2, encodeAnyValue(a))
	return b
}

func encodeAnyString(s string) []byte {
	return appendStringField(nil, 1, s)
}

func encodeAnyValue(a attr) []byte {
	switch a.Kind {
	case attrBool:
		var v uint64
		if a.Bool {
			v = 1
		}
		return appendVarintField(nil, 2, v)
	case attrInt:
		return appendVarintField(nil, 3, uint64(a.Int))
	case attrDouble:
		var b []byte
		b = protowire.AppendTag(b, 4, protowire.Fixed64Type)
		b = protowire.AppendFixed64(b, math.Float64bits(a.Double))
		return b
	case attrStringArray:
		var arr []byte
		for _, s := range a.Array {
			arr = appendBytesField(arr, 1, encodeAnyString(s))
		}
		return appendBytesField(nil, 5, arr)
	default:
		return appendStringField(nil, 1, a.Str)
	}
}

func appendStringField(b []byte, num protowire.Number, s string) []byte {
	b = protowire.AppendTag(b, num, protowire.BytesType)
	return protowire.AppendString(b, s)
}

func appendBytesField(b []byte, num protowire.Number, v []byte) []byte {
	b = protowire.AppendTag(b, num, protowire.BytesType)
	return protowire.AppendBytes(b, v)
}

func appendVarintField(b []byte, num protowire.Number, v uint64) []byte {
	b = protowire.AppendTag(b, num, protowire.VarintType)
	return protowire.AppendVarint(b, v)
}

func appendFixed64Field(b []byte, num protowire.Number, v uint64) []byte {
	b = protowire.AppendTag(b, num, protowire.Fixed64Type)
	return protowire.AppendFixed64(b, v)
}
