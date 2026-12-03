package metafilter

// node 是过滤表达式抽象语法树的节点。求值只读取元数据，
// 节点本身不携带任何可变状态，因此同一个 Filter 可被多个
// goroutine 并发调用 Matches。
type node interface {
	eval(m map[string]any) tri
}

// orNode / andNode 使用扁平子节点列表，避免右结合链表结构，
// 也让两万项 OR 这样的深层表达式求值更快、栈更浅。
type orNode struct{ items []node }

func (n *orNode) eval(m map[string]any) tri {
	r := triFalse
	for _, item := range n.items {
		r = orTri(r, item.eval(m))
	}
	return r
}

type andNode struct{ items []node }

func (n *andNode) eval(m map[string]any) tri {
	r := triTrue
	for _, item := range n.items {
		r = andTri(r, item.eval(m))
	}
	return r
}

// notNode 用计数折叠连续的 NOT：NOT NOT p 归约成两层，
// 一万零一次 NOT 也不会产生一万层节点或一万层求值栈。
type notNode struct {
	count int
	inner node
}

func (n *notNode) eval(m map[string]any) tri {
	t := n.inner.eval(m)
	if n.count&1 == 1 {
		return notTri(t)
	}
	return t
}

// compareNode 是字段与字面值的六种比较。
type compareNode struct {
	field string
	op    operator
	value scalarVal
}

func (n *compareNode) eval(m map[string]any) tri {
	fv := readField(m, n.field)
	if fv.missing {
		// 字段缺失（含显式 null）时任何比较都是未知。
		return triUnknown
	}
	if !fv.list {
		return compareTri(fv.one, n.op, n.value)
	}
	// 列表字段按“存在”理解：有一个元素满足即为真；
	// 类型不匹配的元素只是不满足，不会把整体变成未知。
	// != 是 = 的三值取反，所以空列表在 != 下为真。
	if n.op == opNeq {
		return notTri(listExists(fv.scalars, opEq, n.value))
	}
	return listExists(fv.scalars, n.op, n.value)
}

// listExists 对列表逐个求值，用三值 OR 汇总。
// 没有任何元素满足时：全是未知才未知，否则为假（空列表也是假）。
func listExists(elems []scalarVal, op operator, want scalarVal) tri {
	r := triFalse
	for _, e := range elems {
		r = orTri(r, compareTri(e, op, want))
		if r == triTrue {
			return triTrue
		}
	}
	return r
}

// inNode 是字段 IN / NOT IN。IN 等价于逐个字面值做等于再 OR。
type inNode struct {
	field  string
	values []scalarVal
	negate bool // true 表示 NOT IN
}

func (n *inNode) eval(m map[string]any) tri {
	fv := readField(m, n.field)
	if fv.missing {
		// 字段缺失时 IN 是未知，NOT IN（它的取反）也是未知。
		return triUnknown
	}
	var t tri
	if fv.list {
		t = triFalse
		for _, e := range fv.scalars {
			for _, want := range n.values {
				t = orTri(t, eqTri(e, want))
			}
		}
	} else {
		t = triFalse
		for _, want := range n.values {
			t = orTri(t, eqTri(fv.one, want))
		}
	}
	if n.negate {
		return notTri(t)
	}
	return t
}

// nullNode 是字段 IS NULL / IS NOT NULL，只有真、假两种结果。
type nullNode struct {
	field  string
	negate bool // true 表示 IS NOT NULL
}

func (n *nullNode) eval(m map[string]any) tri {
	isNullVal := isNull(m, n.field)
	if n.negate {
		return boolTri(!isNullVal)
	}
	return boolTri(isNullVal)
}

// Filter 是一次成功解析的产物，不可变且可并发复用。
type Filter struct {
	root node
}

// Matches 判断元数据是否满足过滤条件。三值逻辑中的未知按不匹配
// 处理，因此只有求值结果为真时才返回 true。
func (f *Filter) Matches(metadata map[string]any) bool {
	if f == nil || f.root == nil {
		return true
	}
	return f.root.eval(metadata) == triTrue
}
