package contract

// DatasetCoverage describes the verified rows of one versioned output.
type DatasetCoverage struct {
	Requested int      `json:"requested"`
	Reported  int      `json:"reported"`
	Verified  int      `json:"verified"`
	Keys      []string `json:"keys"`
}

// DatasetRequirement is an explicit opt-in to consume a confirmed subset.
type DatasetRequirement struct {
	MinRows      int      `json:"min_rows"`
	RequiredKeys []string `json:"required_keys,omitempty"`
}

func (r DatasetRequirement) Valid() bool {
	if r.MinRows < 1 || r.MinRows > 10000 || len(r.RequiredKeys) > 10000 {
		return false
	}
	seen := make(map[string]bool, len(r.RequiredKeys))
	for _, key := range r.RequiredKeys {
		if key == "" || len(key) > 512 || seen[key] {
			return false
		}
		seen[key] = true
	}
	return true
}

// DatasetShortfall describes a failed consumer gate without copying business keys.
type DatasetShortfall struct {
	MinRows     int `json:"min_rows"`
	Verified    int `json:"verified"`
	MissingKeys int `json:"missing_keys"`
}

func (r DatasetRequirement) SatisfiedBy(c *DatasetCoverage) bool {
	ok, _ := r.CheckCoverage(c)
	return ok
}

// CheckCoverage only attributes a rejection to thresholds for valid evidence.
func (r DatasetRequirement) CheckCoverage(c *DatasetCoverage) (bool, *DatasetShortfall) {
	if c == nil || c.Verified < 0 || c.Verified != len(c.Keys) || c.Requested < c.Verified || !r.Valid() {
		return false, nil
	}
	seen := make(map[string]bool, len(c.Keys))
	for _, key := range c.Keys {
		if key == "" || seen[key] {
			return false, nil
		}
		seen[key] = true
	}
	missing := 0
	for _, key := range r.RequiredKeys {
		if !seen[key] {
			missing++
		}
	}
	if c.Verified < r.MinRows || missing > 0 {
		return false, &DatasetShortfall{MinRows: r.MinRows, Verified: c.Verified, MissingKeys: missing}
	}
	return true, nil
}
