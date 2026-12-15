package handler

import (
	"math"
	"math/big"
	"strconv"

	"go-backend/internal/store/repo"
)

type tunnelTrafficDelta struct {
	bytesIn  int64
	bytesOut int64
}

var maxInt64Big = big.NewInt(math.MaxInt64)

// calculateBilledFlow applies the tunnel's billing mode (1 = single-direction 1x,
// 2 = dual-direction 2x) and decimal traffic ratio using floor(raw * trafficRatio) * flowType
// settlement with exact decimal arithmetic.
func calculateBilledFlow(rawIn, rawOut int64, tunnelFlow int64, trafficRatio float64) (int64, int64) {
	if rawIn < 0 {
		rawIn = 0
	}
	if rawOut < 0 {
		rawOut = 0
	}
	multiplier := int64(1)
	if tunnelFlow == tunnelFlowBothDirections {
		multiplier = 2
	}
	ratio := trafficRatio
	if math.IsNaN(ratio) || math.IsInf(ratio, 0) || ratio < 0 {
		ratio = 1.0
	}
	if ratio == 0 {
		return 0, 0
	}
	ratioRat, ok := new(big.Rat).SetString(strconv.FormatFloat(ratio, 'f', -1, 64))
	if !ok || ratioRat.Sign() <= 0 {
		return 0, 0
	}
	multBig := big.NewInt(multiplier)
	scale := func(raw int64) int64 {
		if raw <= 0 {
			return 0
		}
		prod := new(big.Rat).Mul(new(big.Rat).SetInt64(raw), ratioRat)
		floored := new(big.Int).Quo(prod.Num(), prod.Denom())
		if floored.Sign() <= 0 {
			return 0
		}
		billed := new(big.Int).Mul(floored, multBig)
		if billed.Cmp(maxInt64Big) >= 0 {
			return math.MaxInt64
		}
		return billed.Int64()
	}
	return scale(rawIn), scale(rawOut)
}

type flowUploadBatch struct {
	resets         repo.FlowResetTargets
	err            error
	flowDeltas     []repo.FlowUploadCounterDelta
	forwardTraffic map[int64]tunnelTrafficDelta
}
