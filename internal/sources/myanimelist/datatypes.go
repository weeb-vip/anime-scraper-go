package myanimelist

import "strings"

// The pieces of data a scrape can produce. "main" (anime metadata + MAL link
// + seasons) is always scraped as the anchor; "characters" and "episodes" are
// the expensive extra crawls the --data flag can skip.
const (
	DataMain       = "main"
	DataCharacters = "characters"
	DataEpisodes   = "episodes"
)

// AllDataTypes is the --data values, in order.
var AllDataTypes = []string{DataMain, DataCharacters, DataEpisodes}

// DataTypes is the set of data a run scrapes.
type DataTypes map[string]bool

// NewDataTypes is the requested types, or all of them when none are given.
func NewDataTypes(types []string) DataTypes {
	out := DataTypes{}
	for _, t := range types {
		out[strings.ToLower(t)] = true
	}
	if len(out) == 0 {
		for _, t := range AllDataTypes {
			out[t] = true
		}
	}
	return out
}

func (d DataTypes) Has(t string) bool { return d[t] }

// ParseDataFlag splits "--data main,episodes" into the valid values and the
// unknown ones (which the command warns about).
func ParseDataFlag(val string) (valid, invalid []string) {
	for _, v := range strings.Split(val, ",") {
		v = strings.ToLower(strings.TrimSpace(v))
		if v == "" {
			continue
		}
		known := false
		for _, t := range AllDataTypes {
			if v == t {
				known = true
				break
			}
		}
		if known {
			valid = append(valid, v)
		} else {
			invalid = append(invalid, v)
		}
	}
	return valid, invalid
}
