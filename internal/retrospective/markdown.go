package retrospective

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/evaluation"
)

var (
	markdownEscape = strings.NewReplacer("_", "\\_", "-", "\\-")
	sensitive      = regexp.MustCompile(`(?i)www\.|[a-z0-9-]+\.[a-z]{2,}\b|authorization|bearer|cookie|password|passwd|secret|token|api[ _-]?key|private[ _-]?key|access[ _-]?key|sk-|ghp_|凭据|密码|密钥|令牌|手机号|电话|邮箱|身份证|住址|姓名|[0-9]{7}|[a-z0-9_-]{24,}`)
	plain          = regexp.MustCompile(`^[\p{Han}a-zA-Z0-9 ，。！？、（）《》；：,.!%()_-]+$`)
	identifier     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,191}$`)
)

func safeText(value string) string {
	value = strings.TrimSpace(value)
	if !plain.MatchString(value) || sensitive.MatchString(value) {
		return "已省略"
	}
	return markdownEscape.Replace(value)
}

func code(value string) string {
	if !identifier.MatchString(value) {
		return "已省略"
	}
	return "`" + value + "`"
}

// Markdown emits approved fields only. Body availability is checked at export
// time and is distinct from the evidence state in the published report.
func Markdown(rev Revision, reports []Report, availability func(Reference, evaluation.Evidence) string) string {
	var out strings.Builder
	fmt.Fprintf(&out, "# 演练复盘 · %s\n\n复盘 %s · %s · %s\n\n", safeText(rev.Notes.Title), code(rev.ID), code(rev.Version), code(rev.Source))
	sections := []struct{ heading, text string }{
		{"观测事实", rev.Notes.Facts}, {"原因假设", rev.Notes.Hypothesis}, {"反例", rev.Notes.Counterexamples},
		{"改进建议", rev.Notes.Improvements}, {"后续验证", rev.Notes.FollowUp},
	}
	for _, section := range sections {
		if section.text == "" {
			continue
		}
		fmt.Fprintf(&out, "## %s\n\n", section.heading)
		for _, line := range strings.Split(section.text, "\n") {
			if strings.TrimSpace(line) != "" {
				fmt.Fprintf(&out, "%s\n\n", safeText(line))
			}
		}
	}
	for _, r := range reports {
		fmt.Fprintf(&out, "## 报告 %s · %s\n\nRun %s · 评测 %s · 规则 %s\n\n", code(r.ReportID), code(r.Version), code(r.RunID), code(r.EvaluationID), code(r.Rule))
		fmt.Fprintf(&out, "运行结果 %s · %s\n\n", code(r.Result.RunStatus), code(r.Result.Reason))
		for _, d := range r.Result.Dimensions {
			fmt.Fprintf(&out, "- %s · %s", code(d.Name), code(d.Status))
			if d.Reason != "" {
				fmt.Fprintf(&out, " · %s", code(d.Reason))
			}
			out.WriteByte('\n')
		}
		out.WriteByte('\n')
		for _, check := range r.Result.Assertions {
			fmt.Fprintf(&out, "- 步骤 %s · 规则 %s · %s · %s\n", safeText(check.Step), code(check.Rule.Version), code(check.Status), code(check.Reason))
		}
		for _, task := range r.Result.Remote {
			id := task.OperationID
			if id == "" {
				id = task.TaskID // historical reports
			}
			fmt.Fprintf(&out, "- 步骤 %s · 远端任务 %s · %s", safeText(task.Step), code(id), code(task.Status))
			if task.Facts != nil && task.Facts.Records != nil && task.Facts.Records.Digest != "" {
				fmt.Fprintf(&out, " · 已保存记录摘要 %s", code(task.Facts.Records.Digest))
			} else {
				out.WriteString(" · 无本地记录摘要")
			}
			out.WriteByte('\n')
		}
		for _, group := range r.Result.Comparisons {
			fmt.Fprintf(&out, "- 任务 %s · %s · 有效配对 %d · 排除 %d", safeText(group.Task.ID), safeText(group.Task.Version), group.Comparable, group.Excluded)
			if group.Delta != nil {
				fmt.Fprintf(&out, " · B 减 A 通过率差 %.2f 个百分点", *group.Delta*100)
			}
			out.WriteByte('\n')
		}
		for _, item := range r.Result.Evidence {
			fmt.Fprintf(&out, "- 证据 %s · 文件 %s · 版本 %s · 发布时 %s · 导出时 %s\n", code(item.ID), code(item.File.ID), code(item.File.Version), code(item.Status), availability(r.Reference, item.Evidence))
		}
		out.WriteByte('\n')
	}
	return out.String()
}
