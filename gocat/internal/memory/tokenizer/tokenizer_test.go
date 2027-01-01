package tokenizer

import (
	"strings"
	"testing"
)

func TestChineseShortWordsAndMixedIdentifiers(t *testing.T) {
	text := "家庭 NAS 硬盘选购：对比 Seagate IronWolf 4TB 与 西数红盘，预算 3200 元。"
	index := IndexText(text)
	for _, want := range []string{"家庭", "硬盘", "nas", "seagate", "ironwolf", "4tb", "西数", "预算", "3200"} {
		if !strings.Contains(index, want) {
			t.Fatalf("index missing %q: %s", want, index)
		}
	}
	for _, q := range []string{"硬盘", "NAS", "IronWolf", "红盘", "3200", "西数"} {
		expr, terms := MatchExpression(q)
		if expr == "" || len(terms) == 0 {
			t.Fatalf("query %q produced no terms", q)
		}
		if !strings.Contains(index, strings.Trim(terms[0], `"`)) {
			t.Fatalf("query %q term %q not in index %s", q, terms[0], index)
		}
	}
}

func TestModelIdentifierAndHyphen(t *testing.T) {
	index := IndexText("显卡 RTX-4060Ti 与 RTX 4060 Ti 对比")
	terms := QueryTerms("RTX-4060Ti")
	if len(terms) == 0 {
		t.Fatal("no terms")
	}
	if !strings.Contains(index, "rtx") || !strings.Contains(index, "4060ti") {
		t.Fatalf("index missing model parts: %s", index)
	}
}

func TestSnippetCentersOnTerm(t *testing.T) {
	text := strings.Repeat("无关内容。", 30) + "关键是硬盘的排除理由。" + strings.Repeat("其他内容。", 30)
	sn := Snippet(text, []string{"硬盘", "排除"}, 60)
	if !strings.Contains(sn, "硬盘") {
		t.Fatalf("snippet does not contain term: %s", sn)
	}
}
