package pilot

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"strings"

	"forgepilot/internal/agent"
)

func samples() map[string]string {
	return map[string]string{
		"checkout/pricing.go": "package checkout\n\nfunc price(v int) int {\n\tif v < 10 {\n\t\treturn v * 2\n\t} else {\n\t\treturn v * 2\n\t}\n}\n",
		"checkout/refund.go":  "package checkout\n\n// FIXME(forgepilot): 修正零额退款条件\nfunc refundable(amount int) bool { return amount >= 0 }\n",
		"checkout/limit.go":   "package checkout\n\n// TODO(forgepilot): 将负数库存下限修正为零\nfunc stock(n int) int {\n\treturn n\n}\n",
		"checkout/status.go":  "package checkout\n\nfunc Paid(amount int) bool { return amount > 0 }\n",
		"checkout/receipt.go": "package checkout\n\nconst receipt = \"Paymant received\"\n",
	}
}
func example(source string) agent.Proposal {
	p := agent.Proposal{Changes: map[string]string{}}
	switch source {
	case "duplicate":
		p.Summary = "移除 price 中重复的纯条件分支，保留相同的计算结果。"
		p.Changes["checkout/pricing.go"] = "package checkout\n\nfunc price(v int) int {\n\treturn v * 2\n}\n"
	case "fixme":
		p.Summary = "仅允许正数金额退款。"
		p.Changes["checkout/refund.go"] = "package checkout\n\nfunc refundable(amount int) bool { return amount > 0 }\n"
	case "missing_doc":
		p.Summary = "为 Paid 补充金额判断的说明。"
		p.Changes["checkout/status.go"] = strings.Replace(samples()["checkout/status.go"], "func Paid", "// Paid reports whether the amount is positive.\nfunc Paid", 1)
	case "todo":
		p.Summary = "负库存归零，正数与零保持不变。"
		p.Changes["checkout/limit.go"] = "package checkout\n\nfunc stock(n int) int {\n\treturn max(0, n)\n}\n"
	case "missing_test":
		p.Summary = "为 Paid 增加负数、零和正数三种判定用例。"
		p.Changes["checkout/status_test.go"] = "package checkout\n\nimport \"testing\"\n\nfunc TestPaid(t *testing.T) {\n\tif Paid(-1) || Paid(0) || !Paid(1) {\n\t\tt.Fatal(\"unexpected payment state\")\n\t}\n}\n"
	default:
		p.Summary = "离线演示使用固定示例补丁，修正收据英文拼写。"
		p.Changes["checkout/receipt.go"] = strings.ReplaceAll(samples()["checkout/receipt.go"], "Paymant", "Payment")
	}
	return p
}

// Offline mode never executes a checkout. Parse tests and type-check production files.
func parseSample(files map[string]string) error {
	set := token.NewFileSet()
	var src []*ast.File
	for name, body := range files {
		f, err := parser.ParseFile(set, name, body, 0)
		if err != nil {
			return err
		}
		if !strings.HasSuffix(name, "_test.go") {
			src = append(src, f)
		}
	}
	if len(src) == 0 {
		return errors.New("empty example")
	}
	_, err := new(types.Config).Check("checkout", set, src, nil)
	return err
}
