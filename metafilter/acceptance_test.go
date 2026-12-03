package metafilter_test

import (
	"errors"
	"strings"
	"testing"

	"metadata-filter-engine/metafilter"
)

func mustParse(t *testing.T, expr string) *metafilter.Filter {
	t.Helper()
	f, err := metafilter.Parse(expr)
	if err != nil {
		t.Fatalf("Parse(%q) unexpected error: %v", expr, err)
	}
	return f
}

func matchSet(t *testing.T, expr string, docs map[string]map[string]any) []string {
	t.Helper()
	f := mustParse(t, expr)
	var got []string
	for id, md := range docs {
		if f.Matches(md) {
			got = append(got, id)
		}
	}
	return got
}

func assertMatches(t *testing.T, expr string, docs map[string]map[string]any, want ...string) {
	t.Helper()
	got := matchSet(t, expr, docs)
	wantSet := map[string]bool{}
	for _, w := range want {
		wantSet[w] = true
	}
	gotSet := map[string]bool{}
	for _, g := range got {
		gotSet[g] = true
	}
	if len(gotSet) != len(got) {
		t.Errorf("expr %q: duplicate matches %v", expr, got)
	}
	if len(gotSet) != len(wantSet) {
		t.Errorf("expr %q: got matches %v, want %v", expr, got, want)
		return
	}
	for w := range wantSet {
		if !gotSet[w] {
			t.Errorf("expr %q: missing expected match %q; got %v", expr, w, got)
		}
	}
}

// 验收数据一的四份文档。
func datasetOne() map[string]map[string]any {
	return map[string]map[string]any{
		"d1": {"year": 2021, "lang": "zh", "tags": []string{"a", "b"}, "draft": false},
		"d2": {"year": 2019, "lang": "en"},
		"d3": {"year": "2020", "lang": "zh", "draft": true},
		"d4": {},
	}
}

func TestDatasetOne(t *testing.T) {
	docs := datasetOne()

	assertMatches(t, "year >= 2020", docs, "d1")
	assertMatches(t, "NOT lang = 'zh'", docs, "d2")
	assertMatches(t, "lang != 'zh' OR year >= 2020", docs, "d1", "d2")
	assertMatches(t, "draft IS NULL OR draft = false", docs, "d1", "d2", "d4")
	assertMatches(t, "tags = 'a' AND NOT tags = 'z'", docs, "d1")
	assertMatches(t, "NOT tags = 'z'", docs, "d1")
	assertMatches(t, "year IN (2019, 2021)", docs, "d1", "d2")
	assertMatches(t, "year NOT IN (2019, 2021)", docs)
	assertMatches(t, "lang IN ('zh','fr') AND year > 2000", docs, "d1")
}

// 核心命题：没有 lang 字段的 d4，在 NOT lang = 'zh' 与
// lang != 'zh' 下结果必须一致（都是未知 → 不匹配）。
func TestNotEqualsConsistencyMissingField(t *testing.T) {
	docs := datasetOne()
	notExpr := mustParse(t, "NOT lang = 'zh'")
	neqExpr := mustParse(t, "lang != 'zh'")
	for id, md := range docs {
		if notExpr.Matches(md) != neqExpr.Matches(md) {
			t.Errorf("doc %s: NOT (=) and != disagree", id)
		}
	}
	d4 := docs["d4"]
	if notExpr.Matches(d4) {
		t.Error("d4 must NOT match NOT lang = 'zh' (unknown)")
	}
	if neqExpr.Matches(d4) {
		t.Error("d4 must NOT match lang != 'zh' (unknown)")
	}
}

// 验收数据四的五份文档。
func datasetFour() map[string]map[string]any {
	return map[string]map[string]any{
		"e1": {},
		"e2": {"tags": []string{}},
		"e3": {"tags": []string{"a", "b"}, "year": 2021},
		"e4": {"year": 2021, "lang": "zh"},
		"e5": {"year": "2021"},
	}
}

func TestDatasetFour(t *testing.T) {
	docs := datasetFour()

	assertMatches(t, "tags != 'a'", docs, "e2")
	assertMatches(t, "NOT tags = 'a'", docs, "e2")
	assertMatches(t, "tags IS NULL", docs, "e1", "e4", "e5")
	assertMatches(t, "year IN (2021, 'x')", docs, "e3", "e4")
	assertMatches(t, "year NOT IN (2019, 'x')", docs)
	assertMatches(t, "year NOT IN (2019, 2020)", docs, "e3", "e4")
	assertMatches(t, "NOT (year = 2021 AND lang = 'en')", docs, "e4")
	assertMatches(t, "NOT (year = 2020 OR lang = 'zh')", docs)
}

// 在所有文档上，NOT (a = x) 与 a != x 的判定必须完全一致。
func TestNotAndNeqEquivalentEverywhere(t *testing.T) {
	docs := datasetFour()
	fields := []string{"tags", "year", "lang"}
	values := []string{"'a'", "2021", "'x'", "2019", "'zh'"}
	for _, field := range fields {
		for _, val := range values {
			notF := mustParse(t, "NOT "+field+" = "+val)
			neqF := mustParse(t, field+" != "+val)
			for id, md := range docs {
				if notF.Matches(md) != neqF.Matches(md) {
					t.Errorf("%s on %s: NOT (= %s) and != %s disagree",
						field, id, val, val)
				}
			}
		}
	}
}

// 数字按浮点数比较：2021 与 2021.0 相等；字符串 "2020" 与
// 数字 2020 类型不同，比较结果是未知而不是假或真。
func TestNumericAndTypeSemantics(t *testing.T) {
	f := mustParse(t, "year = 2021.0")
	if !f.Matches(map[string]any{"year": 2021}) {
		t.Error("2021 should equal 2021.0")
	}
	if f.Matches(map[string]any{"year": 2021.5}) {
		t.Error("2021.5 must not equal 2021.0")
	}
	ge := mustParse(t, "year >= 2020")
	if ge.Matches(map[string]any{"year": "2020"}) {
		t.Error(`string "2020" vs number 2020 must be unknown, not a match`)
	}
	// 未知取反仍是未知：NOT 也不能放过类型不匹配的文档。
	if mustParse(t, "NOT year >= 2020").Matches(map[string]any{"year": "2020"}) {
		t.Error("NOT of unknown must stay unknown")
	}
}

// 字符串里的空白原样保留，记号之间的空白被忽略。
func TestStringWhitespacePreserved(t *testing.T) {
	f := mustParse(t, "name = ' a b '")
	if !f.Matches(map[string]any{"name": " a b "}) {
		t.Error("whitespace inside string literal must be preserved")
	}
	if f.Matches(map[string]any{"name": "a b"}) {
		t.Error("different string must not match")
	}
}

// 两个连续单引号表示一个单引号。
func TestEscapedQuote(t *testing.T) {
	f := mustParse(t, "name = 'it''s'")
	if !f.Matches(map[string]any{"name": "it's"}) {
		t.Error("doubled single quote must decode to one quote")
	}
}

// 关键字不区分大小写，且不能当字段名。
func TestKeywordsCaseInsensitive(t *testing.T) {
	f := mustParse(t, "a = 1 or b = 2")
	if !f.Matches(map[string]any{"b": 2}) {
		t.Error("lowercase or must work")
	}
	f2 := mustParse(t, "A = 1 AND B = 2")
	if !f2.Matches(map[string]any{"A": 1, "B": 2}) {
		t.Error("uppercase AND must work")
	}
	if _, err := metafilter.Parse("or = 1"); err == nil {
		t.Error("keyword must not be usable as field name")
	}
	if _, err := metafilter.Parse("a AND in = 2"); err == nil {
		t.Error("keyword must not be usable as field name")
	}
}

// 布尔值只能用于 = 和 !=，其他运算符在运算符位置报错。
func TestBoolOrderingRejected(t *testing.T) {
	for _, expr := range []string{"flag > true", "flag <= false", "flag >= true"} {
		_, err := metafilter.Parse(expr)
		var pe *metafilter.ParseError
		if !errors.As(err, &pe) {
			t.Errorf("expr %q: expected *ParseError, got %v", expr, err)
		}
	}
	if _, err := metafilter.Parse("flag = true"); err != nil {
		t.Errorf("flag = true should parse: %v", err)
	}
	if _, err := metafilter.Parse("flag != false"); err != nil {
		t.Errorf("flag != false should parse: %v", err)
	}
}

// 验收数据二：解析错误列号，只报告最靠左的一处错误。
func TestParseErrorColumns(t *testing.T) {
	cases := []struct {
		expr string
		col  int
	}{
		{"", 1},
		{"   ", 4},
		{"a IS 5", 6},
		{"a IS NOT", 9},
		{"a NOT 1", 7},
		{"NOT NOT", 8},
		{"(a = 1))", 8},
		{"a IN (1,)", 9},
		{"a == 1", 4},
		{"1 = a", 1},
		{"a = = 'x", 5},
		{"year >= ", 9},
		{"year >> 3", 7},
		{"lang = 'zh", 8},
		{"(a = 1", 7},
		{"a IN ()", 7},
		{"a = 1 b = 2", 7},
		{"flag > true", 6},
		{"地区 = '华东' AND )", 15},
	}
	for _, c := range cases {
		_, err := metafilter.Parse(c.expr)
		var pe *metafilter.ParseError
		if !errors.As(err, &pe) {
			t.Errorf("expr %q: expected ParseError, got %v", c.expr, err)
			continue
		}
		if pe.Col != c.col {
			t.Errorf("expr %q: got col %d, want %d", c.expr, pe.Col, c.col)
		}
	}
}

// 长表达式末尾的错误列号：("a = 1 AND " ×2000) + ")" 应为 20001。
func TestParseErrorColumnLongExpression(t *testing.T) {
	expr := strings.Repeat("a = 1 AND ", 2000) + ")"
	_, err := metafilter.Parse(expr)
	var pe *metafilter.ParseError
	if !errors.As(err, &pe) {
		t.Fatalf("expected ParseError, got %v", err)
	}
	if pe.Col != 20001 {
		t.Errorf("got col %d, want 20001", pe.Col)
	}
}

// 深度压力：括号嵌套一万层。
func TestDeepParentheses(t *testing.T) {
	expr := strings.Repeat("(", 10000) + "a = 1" + strings.Repeat(")", 10000)
	f := mustParse(t, expr)
	if !f.Matches(map[string]any{"a": 1}) {
		t.Error("deeply nested a = 1 should match a=1")
	}
	if f.Matches(map[string]any{"a": 2}) {
		t.Error("deeply nested a = 1 should not match a=2")
	}
}

// NOT 连写一万零一次再接 a = 1：奇数层取反。
func TestManyNots(t *testing.T) {
	expr := strings.Repeat("NOT ", 10001) + "a = 1"
	f := mustParse(t, expr)
	if f.Matches(map[string]any{"a": 1}) {
		t.Error("odd number of NOTs: a=1 must not match")
	}
	if !f.Matches(map[string]any{"a": 2}) {
		t.Error("odd number of NOTs: a=2 must match")
	}
	// 偶数层应当恒等。
	exprEven := strings.Repeat("NOT ", 10000) + "a = 1"
	fe := mustParse(t, exprEven)
	if !fe.Matches(map[string]any{"a": 1}) {
		t.Error("even number of NOTs must cancel out")
	}
}

// 两万项 OR 连接。
func TestLargeOrChain(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 20000; i++ {
		if i > 0 {
			b.WriteString(" OR ")
		}
		b.WriteString("a = 999999")
	}
	b.WriteString(" OR a = 7")
	f := mustParse(t, b.String())
	if !f.Matches(map[string]any{"a": 7}) {
		t.Error("20000-term OR should match when last term matches")
	}
	if f.Matches(map[string]any{"a": 1}) {
		t.Error("20000-term OR should not match a=1")
	}
}

// Matches 不修改传入的元数据。
func TestMetadataNotMutated(t *testing.T) {
	md := map[string]any{"tags": []string{"a", "b"}, "n": 3}
	f := mustParse(t, "tags = 'a' AND n > 1")
	_ = f.Matches(md)
	got := md["tags"].([]string)
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Errorf("metadata mutated: %v", md)
	}
}

// 空列表不算缺失，但任何“存在”比较在空列表上都是假，
// 唯独 != 为真；IS NULL 对空列表为假。
func TestEmptyListSemantics(t *testing.T) {
	md := map[string]any{"tags": []string{}}
	if mustParse(t, "tags = 'a'").Matches(md) {
		t.Error("empty list = 'a' must be false")
	}
	if !mustParse(t, "tags != 'a'").Matches(md) {
		t.Error("empty list != 'a' must be true")
	}
	if mustParse(t, "tags IS NULL").Matches(md) {
		t.Error("empty list is not NULL")
	}
	if !mustParse(t, "tags IS NOT NULL").Matches(md) {
		t.Error("empty list IS NOT NULL must be true")
	}
	if mustParse(t, "tags IN ('a')").Matches(md) {
		t.Error("empty list IN must be false")
	}
	if !mustParse(t, "tags NOT IN ('a')").Matches(md) {
		t.Error("empty list NOT IN must be true")
	}
}

// 列表里类型不匹配的元素只算不满足，不污染整体为未知。
func TestListTypeMismatchElement(t *testing.T) {
	md := map[string]any{"v": []any{1, "x", 2}}
	if !mustParse(t, "v = 2").Matches(md) {
		t.Error("list with a matching element must be true despite type-mixed elements")
	}
	// 没有元素满足：有未知元素 → 整体未知，NOT 也不放行。
	md2 := map[string]any{"v": []any{"x", "y"}}
	if mustParse(t, "v = 1").Matches(md2) {
		t.Error("no matching element with unknown elements must be unknown")
	}
	if mustParse(t, "NOT v = 1").Matches(md2) {
		t.Error("NOT of unknown list comparison must stay unknown")
	}
}
