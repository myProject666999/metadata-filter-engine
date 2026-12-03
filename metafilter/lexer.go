package metafilter

import (
	"strconv"
	"unicode"
)

// tokenKind 是词法记号的种类。
type tokenKind int

const (
	tEOF    tokenKind = iota
	tIdent            // 字段名（汉字算字母）
	tString           // 单引号字符串（引号已剥离，'' 已转义为 '）
	tNumber           // 数字字面量，解析为 float64
	tTrue
	tFalse
	tNull
	tAnd
	tOr
	tNot
	tIn
	tIs
	tLParen
	tRParen
	tComma
	tOp // = != <> < <= > >=
)

type token struct {
	kind tokenKind
	col  int // 记号起点的从 1 开始的字符列号（按 rune 计数）
	str  string
	num  float64
	op   operator
}

// lexer 把表达式按 rune 逐个切词。解析器按需调用 next()，
// 因此最先探测到的词法错误一定位于最靠左的出错记号，
// 与语法错误在同一套规则下竞争“第一处错误”。
type lexer struct {
	runes []rune
	pos   int // 下一个待读 rune 的下标
}

// keyword 把大小写归一后的单词映射为关键字记号。
var keywords = map[string]tokenKind{
	"and":   tAnd,
	"or":    tOr,
	"not":   tNot,
	"in":    tIn,
	"is":    tIs,
	"null":  tNull,
	"true":  tTrue,
	"false": tFalse,
}

func newLexer(expr string) *lexer {
	return &lexer{runes: []rune(expr)}
}

// peek 返回当前 rune，到末尾时返回 0。
func (l *lexer) peek() rune {
	if l.pos >= len(l.runes) {
		return 0
	}
	return l.runes[l.pos]
}

func (l *lexer) skipSpaces() {
	for l.pos < len(l.runes) && isSpace(l.runes[l.pos]) {
		l.pos++
	}
}

// isSpace 按 Unicode 空白判定；字符串内部的空白不经过这里，原样保留。
func isSpace(r rune) bool {
	switch r {
	case ' ', '\t', '\n', '\r', '\v', '\f':
		return true
	}
	return false
}

// isIdentStart / isIdentPart：字段名以字母或下划线开头，
// 后接字母、数字、下划线，汉字按字母处理（unicode.IsLetter
// 天然覆盖汉字等所有 Unicode 字母）。
func isIdentStart(r rune) bool {
	return r == '_' || unicode.IsLetter(r)
}

func isIdentPart(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || (r >= '0' && r <= '9')
}

// next 取下一个记号。出错时返回的 token 携带出错位置的列号，
// kind 为 tEOF，解析器统一把它转成 ParseError。
func (l *lexer) next() token {
	l.skipSpaces()
	if l.pos >= len(l.runes) {
		return token{kind: tEOF, col: l.pos + 1}
	}
	start := l.pos
	col := start + 1
	r := l.runes[l.pos]

	switch {
	case isIdentStart(r):
		return l.lexIdent(col)
	case r == '\'':
		return l.lexString(col)
	case r >= '0' && r <= '9':
		return l.lexNumber(col, false)
	case r == '-':
		// 负号只有后接数字才合法，作为数字字面量的一部分切出；
		// 孤零零的 '-' 是非法字符。
		if l.pos+1 < len(l.runes) && l.runes[l.pos+1] >= '0' && l.runes[l.pos+1] <= '9' {
			l.pos++
			return l.lexNumber(col, true)
		}
		return token{kind: tEOF, col: col}
	case r == '(':
		l.pos++
		return token{kind: tLParen, col: col}
	case r == ')':
		l.pos++
		return token{kind: tRParen, col: col}
	case r == ',':
		l.pos++
		return token{kind: tComma, col: col}
	case r == '=':
		l.pos++
		return token{kind: tOp, col: col, op: opEq}
	case r == '!':
		// 只有 != 是合法记号；孤立的 '!' 是词法错误。
		if l.pos+1 < len(l.runes) && l.runes[l.pos+1] == '=' {
			l.pos += 2
			return token{kind: tOp, col: col, op: opNeq}
		}
		return token{kind: tEOF, col: col}
	case r == '<':
		return l.lexLess(col)
	case r == '>':
		return l.lexGreater(col)
	default:
		// 任何其他字符（包括 '"'、'!'、孤立 '.' 等）都是词法错误，
		// 列号指向该字符本身。
		return token{kind: tEOF, col: col}
	}
}

func (l *lexer) lexIdent(col int) token {
	start := l.pos
	for l.pos < len(l.runes) && isIdentPart(l.runes[l.pos]) {
		l.pos++
	}
	word := string(l.runes[start:l.pos])
	if kind, ok := keywords[lowerASCII(word)]; ok {
		return token{kind: kind, col: col}
	}
	return token{kind: tIdent, col: col, str: word}
}

// lowerASCII 只折叠 ASCII 大小写；关键字本就只由 ASCII 字母组成。
func lowerASCII(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}

func (l *lexer) lexString(col int) token {
	// 开头的单引号已由调用方确认。
	l.pos++
	var out []rune
	for {
		if l.pos >= len(l.runes) {
			// 字符串未闭合：错误列号是起始引号的列号。
			return token{kind: tEOF, col: col}
		}
		r := l.runes[l.pos]
		if r == '\'' {
			l.pos++
			if l.pos < len(l.runes) && l.runes[l.pos] == '\'' {
				// 两个连续单引号表示一个单引号。
				out = append(out, '\'')
				l.pos++
				continue
			}
			return token{kind: tString, col: col, str: string(out)}
		}
		out = append(out, r)
		l.pos++
	}
}

func (l *lexer) lexNumber(col int, negative bool) token {
	start := l.pos
	// 整数部分。
	for l.pos < len(l.runes) && l.runes[l.pos] >= '0' && l.runes[l.pos] <= '9' {
		l.pos++
	}
	// 小数点只有后接数字时才属于数字字面量；形如 "1." 或
	// "1..5" 的写法在小数点处报词法错误。
	if l.pos < len(l.runes) && l.runes[l.pos] == '.' {
		if l.pos+1 < len(l.runes) && l.runes[l.pos+1] >= '0' && l.runes[l.pos+1] <= '9' {
			l.pos++ // 消费 '.'
			for l.pos < len(l.runes) && l.runes[l.pos] >= '0' && l.runes[l.pos] <= '9' {
				l.pos++
			}
		} else {
			return token{kind: tEOF, col: l.pos + 1}
		}
	}
	text := string(l.runes[start:l.pos])
	f, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return token{kind: tEOF, col: col}
	}
	if negative {
		f = -f
	}
	return token{kind: tNumber, col: col, num: f}
}

func (l *lexer) lexLess(col int) token {
	l.pos++ // 消费 '<'
	if l.peek() == '=' {
		l.pos++
		return token{kind: tOp, col: col, op: opLe}
	}
	if l.peek() == '>' {
		// 接受 SQL 风格的 <> 作为不等于。
		l.pos++
		return token{kind: tOp, col: col, op: opNeq}
	}
	return token{kind: tOp, col: col, op: opLt}
}

func (l *lexer) lexGreater(col int) token {
	l.pos++ // 消费 '>'
	if l.peek() == '=' {
		l.pos++
		return token{kind: tOp, col: col, op: opGe}
	}
	return token{kind: tOp, col: col, op: opGt}
}
