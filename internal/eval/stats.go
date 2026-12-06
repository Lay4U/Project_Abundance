// SPDX-License-Identifier: Apache-2.0

package eval

import (
	"math/big"
	"math/rand/v2"
	"sort"
)

// PairedDiffs returns, per task in the same order, correct(subject) minus
// correct(baseline): +1, 0 or -1. Both arms must cover the same tasks in the
// same order; ScoreSubmissions guarantees that.
func PairedDiffs(subject, baseline []TaskOutcome) []int64 {
	out := make([]int64, len(subject))
	for i := range subject {
		out[i] = boolInt(subject[i].Outcome == Correct) - boolInt(baseline[i].Outcome == Correct)
	}
	return out
}

func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

// DeltaPPM is the mean paired difference in ppm, truncated toward zero.
func DeltaPPM(diffs []int64) int64 {
	return sum(diffs) * PPM / int64(len(diffs))
}

// BootstrapCI95PPM is a paired task-resampling bootstrap with a fixed seed. It
// resamples task indices with replacement, sorts the resampled mean differences,
// and returns the lower index floor(0.025*B) and upper index B-1-floor(0.025*B),
// in ppm. The same seed and inputs always give the same interval.
func BootstrapCI95PPM(diffs []int64, seed uint64, resamples int64) (lo, hi int64) {
	n := len(diffs)
	r := rand.New(rand.NewPCG(seed, 0))
	sums := make([]int64, resamples)
	for b := range sums {
		var s int64
		for i := 0; i < n; i++ {
			s += diffs[r.IntN(n)]
		}
		sums[b] = s
	}
	sort.Slice(sums, func(i, j int) bool { return sums[i] < sums[j] })
	k := resamples * 25 / 1000
	lo = sums[k] * PPM / int64(n)
	hi = sums[resamples-1-k] * PPM / int64(n)
	return lo, hi
}

// McNemarExact is the exact two-sided McNemar p-value for b and c discordant
// pairs: 2 * P(X <= min(b,c)) for X ~ Binomial(b+c, 1/2), capped at 1. It is
// returned as an exact rational, so the report can state the fraction.
func McNemarExact(b, c int64) *big.Rat {
	m := b + c
	if m == 0 {
		return big.NewRat(1, 1)
	}
	k := b
	if c < k {
		k = c
	}
	total := new(big.Int)
	for i := int64(0); i <= k; i++ {
		total.Add(total, new(big.Int).Binomial(m, i))
	}
	num := new(big.Int).Mul(total, big.NewInt(2))
	den := new(big.Int).Exp(big.NewInt(2), big.NewInt(m), nil)
	if num.Cmp(den) > 0 {
		num = den
	}
	return new(big.Rat).SetFrac(num, den)
}

// RatPPM returns floor(r * 1e6) for 0 <= r <= 1.
func RatPPM(r *big.Rat) int64 {
	n := new(big.Int).Mul(r.Num(), big.NewInt(PPM))
	n.Quo(n, r.Denom())
	return n.Int64()
}

// HolmAdjust applies Holm's step-down adjustment to the p-values, returned in
// the input order. Ties are broken by input position.
func HolmAdjust(ps []*big.Rat) []*big.Rat {
	m := len(ps)
	idx := make([]int, m)
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(i, j int) bool { return ps[idx[i]].Cmp(ps[idx[j]]) < 0 })
	out := make([]*big.Rat, m)
	var running *big.Rat
	for k, i := range idx {
		adj := new(big.Rat).Mul(ps[i], big.NewRat(int64(m-k), 1))
		if adj.Cmp(big.NewRat(1, 1)) > 0 {
			adj = big.NewRat(1, 1)
		}
		if running == nil || adj.Cmp(running) > 0 {
			running = adj
		}
		out[i] = new(big.Rat).Set(running)
	}
	return out
}

// NearestRank returns the nearest-rank percentile pct (0..100) of values, which
// must be non-empty. It is the value at 1-based rank ceil(pct*n/100).
func NearestRank(values []int64, pct int64) int64 {
	s := append([]int64(nil), values...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	rank := (pct*int64(len(s)) + 99) / 100
	if rank < 1 {
		rank = 1
	}
	return s[rank-1]
}

func sum(v []int64) int64 {
	var s int64
	for _, x := range v {
		s += x
	}
	return s
}
