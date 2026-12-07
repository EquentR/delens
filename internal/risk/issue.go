package risk

import "fmt"

// Code 是配置校验的稳定错误码。每个错误码对应一种独立的问题，供 CLI 导入、
// 管理界面和仓库层按码处理；码值一经发布不得改名。
type Code string

// 分类校验错误码。
const (
	CodeCategoryCodeInvalid               Code = "category_code_invalid"
	CodeCategoryCodeDuplicate             Code = "category_code_duplicate"
	CodeCategoryNameEmpty                 Code = "category_name_empty"
	CodeCategoryCriteriaEmpty             Code = "category_criteria_empty"
	CodeCategoryAlwaysInjectWithoutInject Code = "category_always_inject_without_inject"
	CodeCategoryDegradeInvalid            Code = "category_degrade_invalid"
	CodeCategoryKindInvalid               Code = "category_kind_invalid"

	CodeQuestionFieldMismatch Code = "question_field_mismatch"

	CodeOrdinalLevelsCountInvalid Code = "ordinal_levels_count_invalid"
	CodeOrdinalLevelLabelEmpty    Code = "ordinal_level_label_empty"

	CodeCategoricalOptionsEmpty       Code = "categorical_options_empty"
	CodeCategoricalOptionsTooMany     Code = "categorical_options_too_many"
	CodeCategoricalOptionValueInvalid Code = "categorical_option_value_invalid"
	CodeCategoricalOptionKeyDuplicate Code = "categorical_option_key_duplicate"

	CodeOverrideProtocolUnknown     Code = "override_protocol_unknown"
	CodeOverrideFieldMismatch       Code = "override_field_mismatch"
	CodeOverrideLevelsCountMismatch Code = "override_levels_count_mismatch"
	CodeOverrideOptionsMismatch     Code = "override_options_mismatch"

	// CodeBackfillMissing 保留作为历史已发布错误码；ADR-0010 起回填映射调整为可选，校验不再产出此码。
	CodeBackfillMissing               Code = "backfill_missing"
	CodeBackfillTriggerMissing        Code = "backfill_trigger_missing"
	CodeBackfillTriggerMismatch       Code = "backfill_trigger_mismatch"
	CodeBackfillTriggerOutOfRange     Code = "backfill_trigger_out_of_range"
	CodeBackfillTriggerValueUnknown   Code = "backfill_trigger_value_unknown"
	CodeBackfillTriggerValueDuplicate Code = "backfill_trigger_value_duplicate"
	CodeBackfillValueMissing          Code = "backfill_value_missing"
	CodeBackfillValueMismatch         Code = "backfill_value_mismatch"
	CodeBackfillValueOutOfRange       Code = "backfill_value_out_of_range"
	CodeBackfillValueTypeInvalid      Code = "backfill_value_type_invalid"
	// CodeBackfillValueUnknownOption 保留作为历史已发布错误码；P3-13 起回填模板按目标题通用值域校验，不再依赖源分类选项集，校验不再产出此码。
	CodeBackfillValueUnknownOption Code = "backfill_value_unknown_option"
	CodeBackfillTargetInvalid      Code = "backfill_target_invalid"
	CodeBackfillTargetInjected     Code = "backfill_target_injected"
	CodeBackfillTargetKindInvalid  Code = "backfill_target_kind_invalid"
)

// 问题档案校验错误码。
const (
	CodeProfileProtocolInvalid      Code = "profile_protocol_invalid"
	CodeProfileQuestionIDInvalid    Code = "profile_question_id_invalid"
	CodeProfileQuestionIDInjected   Code = "profile_question_id_injected"
	CodeProfileKindInvalid          Code = "profile_kind_invalid"
	CodeProfileSourceTypeInvalid    Code = "profile_source_type_invalid"
	CodeProfileSourceTypeMismatch   Code = "profile_source_type_mismatch"
	CodeProfileSafeValueMissing     Code = "profile_safe_value_missing"
	CodeProfileSafeValueMismatch    Code = "profile_safe_value_mismatch"
	CodeProfileSafeValueOutOfRange  Code = "profile_safe_value_out_of_range"
	CodeProfileSafeValueTypeInvalid Code = "profile_safe_value_type_invalid"
	CodeProfileConflict             Code = "profile_conflict"
)

// AllCodes 列出全部错误码，供测试与文档遍历。
func AllCodes() []Code {
	return []Code{
		CodeCategoryCodeInvalid, CodeCategoryCodeDuplicate, CodeCategoryNameEmpty, CodeCategoryCriteriaEmpty,
		CodeCategoryAlwaysInjectWithoutInject,
		CodeCategoryDegradeInvalid, CodeCategoryKindInvalid,
		CodeQuestionFieldMismatch,
		CodeOrdinalLevelsCountInvalid, CodeOrdinalLevelLabelEmpty,
		CodeCategoricalOptionsEmpty, CodeCategoricalOptionsTooMany, CodeCategoricalOptionValueInvalid, CodeCategoricalOptionKeyDuplicate,
		CodeOverrideProtocolUnknown, CodeOverrideFieldMismatch, CodeOverrideLevelsCountMismatch, CodeOverrideOptionsMismatch,
		CodeBackfillTriggerMissing, CodeBackfillTriggerMismatch, CodeBackfillTriggerOutOfRange,
		CodeBackfillTriggerValueUnknown, CodeBackfillTriggerValueDuplicate,
		CodeBackfillValueMissing, CodeBackfillValueMismatch, CodeBackfillValueOutOfRange, CodeBackfillValueTypeInvalid,
		CodeBackfillTargetInvalid, CodeBackfillTargetInjected, CodeBackfillTargetKindInvalid,
		CodeProfileProtocolInvalid, CodeProfileQuestionIDInvalid, CodeProfileQuestionIDInjected, CodeProfileKindInvalid,
		CodeProfileSourceTypeInvalid, CodeProfileSourceTypeMismatch,
		CodeProfileSafeValueMissing, CodeProfileSafeValueMismatch, CodeProfileSafeValueOutOfRange, CodeProfileSafeValueTypeInvalid,
		CodeProfileConflict,
	}
}

// Issue 是一条校验问题：错误码、相对被校验对象根的字段路径与中文消息。
// 路径形如 "question.options[2].value"、"backfill.trigger.min_level"，与 JSON 字段名一致。
type Issue struct {
	Code    Code   `json:"code"`
	Path    string `json:"path"`
	Message string `json:"message"`
}

func (i Issue) String() string { return fmt.Sprintf("[%s] %s：%s", i.Code, i.Path, i.Message) }

// Exclusion 是一个被排除的配置项及其全部问题。
type Exclusion struct {
	// Position 是该项在输入切片中的下标。
	Position int `json:"position"`
	// Key 是该项的标识：分类为 code，问题档案为 "协议/题号"。
	Key    string  `json:"key"`
	Issues []Issue `json:"issues"`
}

// Report 列出构建索引时被排除的配置项，按输入顺序排列。空 Report 表示全部项都被接受。
type Report struct {
	Excluded []Exclusion `json:"excluded"`
}

// OK 报告是否没有任何配置项被排除。
func (r Report) OK() bool { return len(r.Excluded) == 0 }

func issuef(code Code, path, format string, args ...any) Issue {
	return Issue{Code: code, Path: path, Message: fmt.Sprintf(format, args...)}
}
