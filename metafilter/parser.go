package metafilter

// operator 标识六种比较运算符。
type operator int

const (
	opEq operator = iota
	opNeq
	opLt
	opLe
	opGt
	opGe
)

// ParseError 是解析失败的错误。Col 是出错记号起点的从 1 开始的
// 字符列号（按 rune 而非字节计数）；表达式在末尾提前结束时，
// Col 为表达式总长度加 1。错误文字不在规格约束内。
type ParseError struct {
	Col int
	msg string
}

func (e *ParseError) Error() string {
	if e.msg != "" {
		return e.msg
	}
	return "parse error"
}

// parser 是手写的递归下降解析器。文法（优先级从低到高）：
//
//	orExpr   := andExpr ( OR andExpr )*
//	andExpr  := notExpr ( AND notExpr )*
//	notExpr  := NOT* primary
//	primary  := '(' orExpr ')' | comparison | inExpr | nullExpr
type parser struct {
	lex *lexer
	cur token
}

// Parse 解析过滤表达式。成功返回不可变的 Filter，失败返回 *ParseError。
func Parse(expr string) (*Filter, error) {
	p := &parser{lex: newLexer(expr)}
	p.advance()
	root, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	if p.cur.kind != tEOF {
		// 完整表达式之后还残留记号（包括多余的右括号），
		// 错误列号指向那个记号。
		return nil, p.fail(p.cur.col)
	}
	return &Filter{root: root}, nil
}

func (p *parser) advance() {
	p.cur = p.lex.next()
}

func (p *parser) fail(col int) *ParseError {
	return &ParseError{Col: col, msg: "syntax error"}
}

func (p *parser) parseOr() (node, error) {
	first, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	items := []node{first}
	for p.cur.kind == tOr {
		p.advance()
		next, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		items = append(items, next)
	}
	if len(items) == 1 {
		return first, nil
	}
	return &orNode{items: items}, nil
}

func (p *parser) parseAnd() (node, error) {
	first, err := p.parseNot()
	if err != nil {
		return nil, err
	}
	items := []node{first}
	for p.cur.kind == tAnd {
		p.advance()
		next, err := p.parseNot()
		if err != nil {
			return nil, err
		}
		items = append(items, next)
	}
	if len(items) == 1 {
		return first, nil
	}
	return &andNode{items: items}, nil
}

func (p *parser) parseNot() (node, error) {
	if p.cur.kind != tNot {
		return p.parsePrimary()
	}
	count := 0
	for p.cur.kind == tNot {
		count++
		p.advance()
	}
	inner, err := p.parsePrimary()
	if err != nil {
		return nil, err
	}
	return &notNode{count: count, inner: inner}, nil
}

func (p *parser) parsePrimary() (node, error) {
	switch p.cur.kind {
	case tLParen:
		p.advance()
		inner, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		if p.cur.kind != tRParen {
			// 缺少右括号（或提前结束）：列号落在当前记号，
			// 提前结束时即总长度加 1。
			return nil, p.fail(p.cur.col)
		}
		p.advance()
		return inner, nil
	case tIdent:
		return p.parseFieldExpr()
	default:
		// 空表达式、关键字或字面值出现在基本项开头（如
		// "1 = a"、"NOT NOT"）都在此处报错，列号指向当前记号。
		return nil, p.fail(p.cur.col)
	}
}

// parseFieldExpr 处理以字段名开头的四种基本项：比较、IN、NOT IN、
// IS NULL / IS NOT NULL。
func (p *parser) parseFieldExpr() (node, error) {
	field := p.cur.str
	p.advance()

	switch p.cur.kind {
	case tIs:
		return p.parseIsNull(field)
	case tIn:
		return p.parseIn(field, false)
	case tNot:
		// 字段后唯一合法的 NOT 是 NOT IN。
		p.advance()
		if p.cur.kind != tIn {
			return nil, p.fail(p.cur.col)
		}
		return p.parseIn(field, true)
	case tOp:
		return p.parseComparison(field)
	default:
		// 字段后面缺少运算符，或出现了 AND/OR/右括号等。
		return nil, p.fail(p.cur.col)
	}
}

func (p *parser) parseComparison(field string) (node, error) {
	opTok := p.cur
	p.advance()
	val, err := p.parseLiteral()
	if err != nil {
		return nil, err
	}
	// 布尔值只能与 =、!= 搭配，其他运算符在运算符的位置报错。
	if val.kind == kBool && opTok.op != opEq && opTok.op != opNeq {
		return nil, p.fail(opTok.col)
	}
	return &compareNode{field: field, op: opTok.op, value: val}, nil
}

func (p *parser) parseIn(field string, negate bool) (node, error) {
	// 当前记号是 IN（NOT IN 的 NOT 已由调用方消费）。
	p.advance()
	if p.cur.kind != tLParen {
		return nil, p.fail(p.cur.col)
	}
	p.advance()
	if p.cur.kind == tRParen {
		// 空列表不合法，列号指向右括号。
		return nil, p.fail(p.cur.col)
	}
	var values []scalarVal
	for {
		val, err := p.parseLiteral()
		if err != nil {
			return nil, err
		}
		values = append(values, val)
		if p.cur.kind != tComma {
			break
		}
		// 逗号之后必须还是值；"a IN (1,)" 在逗号处的下一个
		// 记号（右括号）上报错。
		p.advance()
	}
	if p.cur.kind != tRParen {
		return nil, p.fail(p.cur.col)
	}
	p.advance()
	return &inNode{field: field, values: values, negate: negate}, nil
}

func (p *parser) parseIsNull(field string) (node, error) {
	// 当前记号是 IS。
	p.advance()
	negate := false
	if p.cur.kind == tNot {
		negate = true
		p.advance()
	}
	if p.cur.kind != tNull {
		// "a IS 5" 指向 5；"a IS NOT" 提前结束指向长度加 1。
		return nil, p.fail(p.cur.col)
	}
	p.advance()
	return &nullNode{field: field, negate: negate}, nil
}

// parseLiteral 读取一个字面值（字符串、数字、true、false）。
// NULL 不是字面值，关键字也不能充当值，遇到时在当前记号上报错。
func (p *parser) parseLiteral() (scalarVal, error) {
	switch p.cur.kind {
	case tString:
		v := scalarVal{kind: kString, s: p.cur.str}
		p.advance()
		return v, nil
	case tNumber:
		v := scalarVal{kind: kNumber, f: p.cur.num}
		p.advance()
		return v, nil
	case tTrue:
		p.advance()
		return scalarVal{kind: kBool, b: true}, nil
	case tFalse:
		p.advance()
		return scalarVal{kind: kBool, b: false}, nil
	default:
		return scalarVal{}, p.fail(p.cur.col)
	}
}
