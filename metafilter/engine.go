package metafilter

import "errors"

// ErrBadConfig 在 MaxFetch 不大于 0 时返回。
var ErrBadConfig = errors.New("metafilter: MaxFetch must be greater than 0")

// errBadK 在 Search 的 k 不大于 0 时返回。
var errBadK = errors.New("metafilter: k must be greater than 0")

// Candidate 是后端返回的一个候选：文档编号及其相关性分数。
// 后端保证候选已按分数从高到低排好序。
type Candidate struct {
	DocID string
	Score float64
}

// Backend 是向量检索后端。Fetch 返回排名最靠前的 n 个候选，
// 最多返回库内全部文档；当库内候选不足 n 个时，返回的数量
// 少于请求数量，以此告诉调用方库已经看完。
type Backend interface {
	Fetch(queryVector []float64, n int) ([]Candidate, error)
}

// MetadataStore 是元数据库。按文档编号取元数据；查不到的文档
// 按没有任何字段处理，即返回 nil 映射且不报错。
type MetadataStore interface {
	Get(docID string) (map[string]any, error)
}

// Result 是 Search 的一条命中，沿用后端的排名顺序。
type Result = Candidate

// Engine 把过滤条件结合进向量检索。Engine 本身在构造后不可变，
// Search 可被多个 goroutine 并发调用。
type Engine struct {
	backend  Backend
	store    MetadataStore
	maxFetch int
}

// NewEngine 构造引擎。maxFetch 不大于 0 时返回 ErrBadConfig。
func NewEngine(backend Backend, store MetadataStore, maxFetch int) (*Engine, error) {
	if maxFetch <= 0 {
		return nil, ErrBadConfig
	}
	return &Engine{backend: backend, store: store, maxFetch: maxFetch}, nil
}

// Search 用 queryVector 取候选，按 filter 过滤，返回满足条件的、
// 排名最靠前的 k 个文档，次序与后端一致。
//
// 候选不足 k 个时会逐步加大请求量继续向后端索要，直到累计拿到
// maxFetch 个候选，或后端某次返回的数量少于请求数量（库已看完）。
// 任何一次请求都不会超过 maxFetch 个。第二个返回值 partial 为 true
// 表示因达到 maxFetch 上限而停下且命中不足 k 个；库看完而不足则
// 为 false。后端或元数据库返回错误时，原样返回该错误，不返回
// 已经凑到的部分结果。
func (e *Engine) Search(queryVector []float64, k int, filter *Filter) ([]Result, bool, error) {
	if k <= 0 {
		return nil, false, errBadK
	}

	var (
		matches   []Result
		seen      = make(map[string]struct{})
		fetched   int // 已向后端累计请求并纳入考量的候选数
		exhausted bool
	)

	// 首轮先索要 k 个（但不超过上限），之后每轮把请求量翻倍，
	// 同样以 maxFetch 封顶。
	nextN := k
	if nextN > e.maxFetch {
		nextN = e.maxFetch
	}

	for len(matches) < k && !exhausted && fetched < e.maxFetch {
		n := nextN
		if remain := e.maxFetch - fetched; n > remain {
			n = remain
		}

		cands, err := e.backend.Fetch(queryVector, n)
		if err != nil {
			// 原样返回后端错误，丢弃已经凑到的结果。
			return nil, false, err
		}
		if len(cands) < n {
			// 后端给不出请求的数量，说明库已经看完。
			exhausted = true
		}
		if len(cands) == 0 {
			// 库已空：没有新候选可处理，直接退出，避免空转。
			break
		}

		before := fetched
		for _, cand := range cands {
			if _, dup := seen[cand.DocID]; dup {
				// 防御性去重：正常后端不应跨批次重复返回同一文档。
				continue
			}
			seen[cand.DocID] = struct{}{}
			fetched++

			md, err := e.store.Get(cand.DocID)
			if err != nil {
				// 元数据库错误同样原样返回，不返回部分结果。
				return nil, false, err
			}
			if filter.Matches(md) {
				matches = append(matches, cand)
				if len(matches) == k {
					break
				}
			}
		}
		if fetched == before {
			// 整批都是重复文档，继续请求也不会有进展。
			break
		}

		// 下一轮翻倍扩大请求量，但绝不超过 maxFetch。
		nextN *= 2
		if nextN > e.maxFetch {
			nextN = e.maxFetch
		}
	}

	partial := len(matches) < k && !exhausted
	return matches, partial, nil
}
