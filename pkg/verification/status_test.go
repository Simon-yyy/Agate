package verification

import "testing"

func TestVerdict(t *testing.T) {
	for _, s := range []TestStatus{TestPassed, TestFailed, TestNoSuite, TestNoToolchain, TestInvalidConfig, TestNoCases, ""} {
		if s.Accepted(true) != (s == TestPassed) || s.Accepted(false) != (s == TestPassed || s == TestNoToolchain || s == TestNoSuite) {
			t.Errorf("错误的接受条件 %q", s)
		}
	}
	for _, c := range []struct {
		static, dynamic string
		failed, partial bool
		want            string
	}{
		{"passed", "passed", false, false, "PASS"},
		{"passed", "passed", true, true, "FAIL"},
		{"passed", "passed", false, true, "PARTIAL"},
		{"passed", "skipped", false, false, "PARTIAL"},
		{"blocked", "skipped", false, true, "FAIL"},
		{"passed", "failed", false, false, "FAIL"},
		{"", "", false, false, "PARTIAL"},
	} {
		if got := OverallStatus(c.static, c.dynamic, c.failed, c.partial); got != c.want {
			t.Errorf("%+v 实际为 %s", c, got)
		}
	}
}
