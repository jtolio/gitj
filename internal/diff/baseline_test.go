package diff

import (
	"flag"
	"testing"
)

var truthReport = flag.Bool("truth.report", false, "report the wrong cases of the generated tests that are within their baseline")

// baseline holds, by test, the number of generated cases that are known
// to be shown otherwise than the test expects, at the default number of
// seeds. A test fails when it finds more. The generated inputs are small
// and repetitive, so the numbers guard against regressions. They are not
// rates of real diffs.
var baseline = map[string]int{
	"TestMetaSwap":                                  6,
	"TestMetaIndent":                                1,
	"TestTruth/MoveWithin":                          10,
	"TestTruth/MoveWithinEdit":                      4,
	"TestTruth/MoveWithinSwap":                      2,
	"TestTruth/Exchange":                            26,
	"TestTruth/ReplaceBody":                         179,
	"TestTruthCombined":                             102,
	"TestTruthCombinedSound":                        31,
	"TestTruthInterference/InSourceDeletes/[0_1_2]": 8,
	"TestTruthInterference/InSourceDeletes/[0_2_1]": 8,
	"TestTruthInterference/InSourceDeletes/[1_0_2]": 8,
	"TestTruthInterference/InSourceDeletes/[1_2_0]": 8,
	"TestTruthInterference/InSourceDeletes/[2_0_1]": 8,
	"TestTruthInterference/InSourceDeletes/[2_1_0]": 8,
	"TestTruthInterference/InSourceAdds/[0_1_2]":    32,
	"TestTruthInterference/InSourceAdds/[0_2_1]":    32,
	"TestTruthInterference/InSourceAdds/[1_0_2]":    32,
	"TestTruthInterference/InSourceAdds/[1_2_0]":    32,
	"TestTruthInterference/InSourceAdds/[2_0_1]":    32,
	"TestTruthInterference/InSourceAdds/[2_1_0]":    32,
	"TestTruthInterference/InDestDeletes/[0_1_2]":   8,
	"TestTruthInterference/InDestDeletes/[0_2_1]":   8,
	"TestTruthInterference/InDestDeletes/[1_0_2]":   8,
	"TestTruthInterference/InDestDeletes/[1_2_0]":   8,
	"TestTruthInterference/InDestDeletes/[2_0_1]":   8,
	"TestTruthInterference/InDestDeletes/[2_1_0]":   8,
	"TestTruthInterference/InDestAdds/[0_1_2]":      2,
	"TestTruthInterference/InDestAdds/[0_2_1]":      2,
	"TestTruthInterference/InDestAdds/[1_0_2]":      2,
	"TestTruthInterference/InDestAdds/[1_2_0]":      2,
	"TestTruthInterference/InDestAdds/[2_0_1]":      2,
	"TestTruthInterference/InDestAdds/[2_1_0]":      2,
}

// withinBaseline reports whether a generated test with bad wrong cases is
// no worse than its baseline. Without the default seeds there is none.
func withinBaseline(t *testing.T, bad int) bool {
	if *truthSeed >= 0 || *truthN != defaultTruthN {
		return bad == 0
	}
	t.Logf("score %s %d", t.Name(), bad)
	return bad <= baseline[t.Name()]
}
