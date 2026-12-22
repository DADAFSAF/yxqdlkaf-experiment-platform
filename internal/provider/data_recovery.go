package provider

import (
	"context"
	"encoding/json"
	"io"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/capability"
	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// ReadPublishedDataset rechecks the actual rows against the frozen generator request.
func ReadPublishedDataset(ctx context.Context, r io.Reader, payload []byte, reported int) (contract.DatasetCoverage, error) {
	intent, err := capability.ReadGeneratorIntent(payload)
	if err != nil {
		return contract.DatasetCoverage{}, err
	}
	data, err := io.ReadAll(io.LimitReader(r, capability.ComparisonInputMaxBytes+1))
	if err != nil {
		return contract.DatasetCoverage{}, err
	}
	if len(data) > capability.ComparisonInputMaxBytes || reported < 0 || reported > capability.ComparisonInputMaxRows {
		return contract.DatasetCoverage{}, ErrInvalidGeneratedDataset
	}
	return verifiedDataset(ctx, data, intent, reported)
}

// ReadPublishedComparison uses the same result validator as initial collection.
func ReadPublishedComparison(r io.Reader, payload []byte) (contract.ComparisonCounts, error) {
	var intent capability.ComparisonIntent
	if err := json.Unmarshal(payload, &intent); err != nil {
		return contract.ComparisonCounts{}, err
	}
	mapping, err := capability.DecodeComparisonMapping(intent.Mapping)
	if err != nil {
		return contract.ComparisonCounts{}, err
	}
	data, err := io.ReadAll(io.LimitReader(r, maxComparisonOutput+1))
	if err != nil {
		return contract.ComparisonCounts{}, err
	}
	return verifyComparison(data, mapping)
}
