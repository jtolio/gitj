package diff

import (
	"flag"
	"testing"
)

// The tests compare files with the engine that this flag names, so that
// one set of tests judges every engine.
var engineName = flag.String("diff.engine", "cases", "engine of Engines that the tests run")

func diffFiles(files []*File) {
	Engines[*engineName](files)
}

// knownWrong skips a test whose expectation an engine is known not to
// meet. The test still runs with the other engines.
func knownWrong(t *testing.T, engines ...string) {
	t.Helper()
	for _, e := range engines {
		if e == *engineName {
			t.Skipf("the %s engine is known to show this differently", e)
		}
	}
}

var truthReport = flag.Bool("truth.report", false, "report the wrong cases of the generated tests that are within their baseline")

// baseline holds, by engine and test, the number of generated cases that
// the engine is known to show otherwise than the test expects, at the
// default number of seeds. A test fails when it finds more. The generated
// inputs are small and repetitive, so the numbers compare engines and
// guard against regressions. They are not rates of real diffs.
var baseline = map[string]map[string]int{
	"cases": {
		"TestMetaSwap":                                  4,
		"TestMetaFileOrder":                             1,
		"TestMetaIndent":                                1,
		"TestTruth/MoveWithin":                          10,
		"TestTruth/MoveWithinEdit":                      20,
		"TestTruth/MoveAcrossEdit":                      6,
		"TestTruth/MoveWithinSwap":                      2,
		"TestTruth/Exchange":                            26,
		"TestTruth/ReplaceBody":                         184,
		"TestTruthCombined":                             111,
		"TestTruthCombinedSound":                        38,
		"TestTruthInterference/InSourceDeletes/[0_1_2]": 8,
		"TestTruthInterference/InSourceDeletes/[0_2_1]": 8,
		"TestTruthInterference/InSourceDeletes/[1_0_2]": 8,
		"TestTruthInterference/InSourceDeletes/[1_2_0]": 8,
		"TestTruthInterference/InSourceDeletes/[2_0_1]": 8,
		"TestTruthInterference/InSourceDeletes/[2_1_0]": 8,
		"TestTruthInterference/InSourceAdds/[0_1_2]":    28,
		"TestTruthInterference/InSourceAdds/[0_2_1]":    28,
		"TestTruthInterference/InSourceAdds/[1_0_2]":    28,
		"TestTruthInterference/InSourceAdds/[1_2_0]":    28,
		"TestTruthInterference/InSourceAdds/[2_0_1]":    28,
		"TestTruthInterference/InSourceAdds/[2_1_0]":    28,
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
	},
}

// withinBaseline reports whether a generated test with bad wrong cases is
// no worse than its baseline. Without the default seeds there is none.
func withinBaseline(t *testing.T, bad int) bool {
	if *truthSeed >= 0 || *truthN != defaultTruthN {
		return bad == 0
	}
	return bad <= baseline[*engineName][t.Name()]
}
