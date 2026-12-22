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

func (r DatasetRequirement) SatisfiedBy(c *DatasetCoverage) bool {
	if c == nil || c.Verified < r.MinRows || c.Verified != len(c.Keys) || c.Requested < c.Verified {
		return false
	}
	seen := make(map[string]bool, len(c.Keys))
	for _, key := range c.Keys {
		if key == "" || seen[key] {
			return false
		}
		seen[key] = true
	}
	for _, key := range r.RequiredKeys {
		if !seen[key] {
			return false
		}
	}
	return true
}
