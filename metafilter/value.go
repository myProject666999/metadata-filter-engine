package metafilter

import "reflect"

// tri 是三值逻辑的取值：未知、假、真。
type tri int8

const (
	triUnknown tri = iota
	triFalse
	triTrue
)

func boolTri(b bool) tri {
	if b {
		return triTrue
	}
	return triFalse
}

// notTri 实现三值 NOT：真变假、假变真、未知仍是未知。
func notTri(t tri) tri {
	switch t {
	case triTrue:
		return triFalse
	case triFalse:
		return triTrue
	default:
		return triUnknown
	}
}

// andTri 实现三值 AND：有假则假，否则有未知则未知，否则为真。
func andTri(a, b tri) tri {
	if a == triFalse || b == triFalse {
		return triFalse
	}
	if a == triUnknown || b == triUnknown {
		return triUnknown
	}
	return triTrue
}

// orTri 实现三值 OR：有真则真，否则有未知则未知，否则为假。
func orTri(a, b tri) tri {
	if a == triTrue || b == triTrue {
		return triTrue
	}
	if a == triUnknown || b == triUnknown {
		return triUnknown
	}
	return triFalse
}

// 标量值的三种类型。kUnsupported 表示出现了规格之外的 Go 类型，
// 对它的一切比较都按未知处理。
const (
	kUnsupported = iota
	kString
	kNumber
	kBool
)

type scalarVal struct {
	kind int
	s    string
	f    float64
	b    bool
}

// toScalar 把 Go 值归一化为标量。数字统一按 float64 处理，
// 因此 2021 与 2021.0 相等。
func toScalar(v any) scalarVal {
	switch x := v.(type) {
	case nil:
		return scalarVal{kind: kUnsupported}
	case string:
		return scalarVal{kind: kString, s: x}
	case bool:
		return scalarVal{kind: kBool, b: x}
	case float64:
		return scalarVal{kind: kNumber, f: x}
	case float32:
		return scalarVal{kind: kNumber, f: float64(x)}
	case int:
		return scalarVal{kind: kNumber, f: float64(x)}
	case int8:
		return scalarVal{kind: kNumber, f: float64(x)}
	case int16:
		return scalarVal{kind: kNumber, f: float64(x)}
	case int32:
		return scalarVal{kind: kNumber, f: float64(x)}
	case int64:
		return scalarVal{kind: kNumber, f: float64(x)}
	case uint:
		return scalarVal{kind: kNumber, f: float64(x)}
	case uint8:
		return scalarVal{kind: kNumber, f: float64(x)}
	case uint16:
		return scalarVal{kind: kNumber, f: float64(x)}
	case uint32:
		return scalarVal{kind: kNumber, f: float64(x)}
	case uint64:
		return scalarVal{kind: kNumber, f: float64(x)}
	case uintptr:
		return scalarVal{kind: kNumber, f: float64(x)}
	default:
		return scalarVal{kind: kUnsupported}
	}
}

// fieldValue 是一个字段求值前的归一化结果。
// missing 表示字段缺失（与 null 等价）；list 表示值是列表。
// 注意空列表 list=true 且 scalars 长度为 0，但 missing=false。
type fieldValue struct {
	missing bool
	list    bool
	one     scalarVal
	scalars []scalarVal
}

// readField 从元数据中读取并归一化一个字段。它只读不写，
// 不会修改传入的 map；nil map 上的读取也是安全的。
func readField(m map[string]any, name string) fieldValue {
	v, ok := m[name]
	if !ok || v == nil {
		return fieldValue{missing: true}
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Slice, reflect.Array:
		scalars := make([]scalarVal, 0, rv.Len())
		for i := 0; i < rv.Len(); i++ {
			scalars = append(scalars, toScalar(rv.Index(i).Interface()))
		}
		return fieldValue{list: true, scalars: scalars}
	default:
		return fieldValue{one: toScalar(v)}
	}
}

// isNull 判断字段是否为空：字段缺失或显式 null 为空，
// 空列表不为空。
func isNull(m map[string]any, name string) bool {
	v, ok := m[name]
	return !ok || v == nil
}

// eqTri 是标量相等判断的三值版本。类型不同（包括字符串 "2020"
// 与数字 2020）是未知，而不是假。
func eqTri(a, b scalarVal) tri {
	if a.kind == kUnsupported || b.kind == kUnsupported || a.kind != b.kind {
		return triUnknown
	}
	switch a.kind {
	case kString:
		return boolTri(a.s == b.s)
	case kBool:
		return boolTri(a.b == b.b)
	case kNumber:
		return boolTri(a.f == b.f)
	default:
		return triUnknown
	}
}

// orderTri 处理 < <= > >= 四个运算符。字符串按码点序比较
// （UTF-8 字节序与码点序一致，Go 的字符串比较天然满足）。
func orderTri(a scalarVal, op operator, b scalarVal) tri {
	if a.kind == kUnsupported || b.kind == kUnsupported || a.kind != b.kind {
		return triUnknown
	}
	var less, greater bool
	switch a.kind {
	case kNumber:
		less, greater = a.f < b.f, a.f > b.f
	case kString:
		less, greater = a.s < b.s, a.s > b.s
	default:
		// 布尔参与排序在解析期就被拒绝，这里防御性按未知处理。
		return triUnknown
	}
	switch op {
	case opLt:
		return boolTri(less)
	case opLe:
		return boolTri(!greater)
	case opGt:
		return boolTri(greater)
	case opGe:
		return boolTri(!less)
	default:
		return triUnknown
	}
}

// compareTri 统一处理六个比较运算符。!= 直接定义为 = 的三值取反，
// 从而保证 a != x 与 NOT (a = x) 在任何情况下（含未知）都一致。
func compareTri(a scalarVal, op operator, b scalarVal) tri {
	switch op {
	case opEq:
		return eqTri(a, b)
	case opNeq:
		return notTri(eqTri(a, b))
	default:
		return orderTri(a, op, b)
	}
}
