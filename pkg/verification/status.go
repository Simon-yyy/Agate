// Package verification 为命令、报告和角色接力提供统一的验证结论。
package verification

type TestStatus string

const (
	TestPassed        TestStatus = "passed"
	TestFailed        TestStatus = "failed"
	TestNoSuite       TestStatus = "no_test_suite"
	TestNoToolchain   TestStatus = "no_toolchain"
	TestInvalidConfig TestStatus = "invalid_config"
	TestNoCases       TestStatus = "no_test_cases"
)

func (s TestStatus) Skipped() bool             { return s == TestNoSuite || s == TestNoToolchain }
func (s TestStatus) Accepted(strict bool) bool { return s == TestPassed || (!strict && s.Skipped()) }

// OverallStatus 仅在各项证据都完整时给出 PASS。
func OverallStatus(static, dynamic string, failed, partial bool) string {
	if failed || static == "failed" || static == "blocked" || dynamic == "failed" || dynamic == "blocked" {
		return "FAIL"
	}
	if partial || static != "passed" || dynamic != "passed" {
		return "PARTIAL"
	}
	return "PASS"
}
