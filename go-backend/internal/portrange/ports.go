// Package portrange handles a node's comma-separated list of ports and inclusive ranges.
package portrange

import (
	"sort"
	"strconv"
	"strings"
)

type Range struct {
	Min int `json:"min"`
	Max int `json:"max"`
}

type Ranges []Range

// Parse returns sorted, disjoint ranges. An empty spec places no restriction
// on manual selection. Malformed specs admit no ports.
func Parse(spec string) Ranges {
	if strings.TrimSpace(spec) == "" {
		return Ranges{{1, 65535}}
	}
	ranges := Ranges{}
	for _, item := range strings.Split(spec, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		first, last, span := strings.Cut(item, "-")
		lo, err := strconv.Atoi(strings.TrimSpace(first))
		if err != nil || lo < 1 || lo > 65535 {
			return Ranges{}
		}
		hi := lo
		if span {
			hi, err = strconv.Atoi(strings.TrimSpace(last))
			if err != nil || hi < lo || hi > 65535 {
				return Ranges{}
			}
		}
		ranges = append(ranges, Range{lo, hi})
	}
	if len(ranges) == 0 {
		return Ranges{}
	}
	sort.Slice(ranges, func(i, j int) bool { return ranges[i].Min < ranges[j].Min })
	merged := ranges[:0]
	for _, current := range ranges {
		n := len(merged)
		if n > 0 && current.Min <= merged[n-1].Max+1 {
			merged[n-1].Max = max(merged[n-1].Max, current.Max)
		} else {
			merged = append(merged, current)
		}
	}
	return merged
}

func (ranges Ranges) Contains(port int) bool {
	for _, r := range ranges {
		if port >= r.Min && port <= r.Max {
			return true
		}
	}
	return false
}

func (ranges Ranges) Intersect(other Ranges) Ranges {
	common := Ranges{}
	for len(ranges) > 0 && len(other) > 0 {
		a, b := ranges[0], other[0]
		lo, hi := max(a.Min, b.Min), min(a.Max, b.Max)
		if lo <= hi {
			common = append(common, Range{lo, hi})
		}
		if a.Max <= b.Max {
			ranges = ranges[1:]
		} else {
			other = other[1:]
		}
	}
	return common
}

func (ranges Ranges) Ports() []int {
	var ports []int
	for _, r := range ranges {
		for p := r.Min; p <= r.Max; p++ {
			ports = append(ports, p)
		}
	}
	return ports
}
