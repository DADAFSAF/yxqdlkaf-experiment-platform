package contract

// ComparisonCounts separates confirmed differences from keys awaiting evidence.
type ComparisonCounts struct {
	LeftRows             int `json:"left_rows"`
	RightRows            int `json:"right_rows"`
	LeftInvalid          int `json:"left_invalid_key_rows"`
	RightInvalid         int `json:"right_invalid_key_rows"`
	Missing              int `json:"missing_keys"`
	Extra                int `json:"extra_keys"`
	Pending              int `json:"pending_keys"`
	LeftDuplicates       int `json:"left_duplicate_keys"`
	RightDuplicates      int `json:"right_duplicate_keys"`
	LeftExtraRows        int `json:"left_extra_duplicate_rows"`
	RightExtraRows       int `json:"right_extra_duplicate_rows"`
	FieldCompared        int `json:"field_compared_keys"`
	FieldDifferenceKeys  int `json:"field_difference_keys"`
	FieldDifferenceItems int `json:"field_difference_items"`
}
