package metafilter_test

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	"metadata-filter-engine/metafilter"
)

// fakeBackend 按排名 r001..rN 返回候选，记录每次请求的 n，
// 并可按需返回错误。Fetch 的语义与规格一致：每次返回全库排名
// 最靠前的 n 个候选，因此这里维护一个游标，跨批次按排名向后推进，
// 同时保证每次“逻辑上返回的”仍是同一个 top-n 前缀。
type fakeBackend struct {
	size      int
	requests  []int
	cursor    int
	failAfter int // 前 failAfter 次请求后开始报错；0 表示不报错
	err       error
	mu        sync.Mutex
}

func (b *fakeBackend) Fetch(_ []float64, n int) ([]metafilter.Candidate, error) {
	b.mu.Lock()
	b.requests = append(b.requests, n)
	fail := b.failAfter > 0 && len(b.requests) > b.failAfter
	b.mu.Unlock()
	if fail {
		return nil, b.err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	avail := b.size - b.cursor
	take := n
	if take > avail {
		take = avail
	}
	out := make([]metafilter.Candidate, take)
	for i := 0; i < take; i++ {
		rank := b.cursor + i + 1
		out[i] = metafilter.Candidate{
			DocID: fmt.Sprintf("r%03d", rank),
			Score: float64(b.size - rank + 1),
		}
	}
	b.cursor += take
	return out, nil
}

func (b *fakeBackend) maxRequest() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	m := 0
	for _, n := range b.requests {
		if n > m {
			m = n
		}
	}
	return m
}

// fakeStore 仅对命中集合里的文档返回“满足条件”的元数据，
// 其余文档返回空元数据（相当于没有任何字段）。
type fakeStore struct {
	hits map[string]bool
	err  error
}

func (s *fakeStore) Get(docID string) (map[string]any, error) {
	if s.err != nil {
		return nil, s.err
	}
	if s.hits[docID] {
		return map[string]any{"ok": true}, nil
	}
	return map[string]any{}, nil
}

func hitFilter(t *testing.T) *metafilter.Filter {
	t.Helper()
	return mustParse(t, "ok = true")
}

func ids(cands []metafilter.Result) []string {
	out := make([]string, len(cands))
	for i, c := range cands {
		out[i] = c.DocID
	}
	return out
}

// 验收数据三：100 篇文档，仅排名 40、70、95 满足条件。
func newHundredDocEnv() (*fakeBackend, *fakeStore) {
	return &fakeBackend{size: 100},
		&fakeStore{hits: map[string]bool{"r040": true, "r070": true, "r095": true}}
}

func TestEngineSearchCases(t *testing.T) {
	filter := hitFilter(t)

	type spec struct {
		name     string
		k        int
		maxFetch int
		wantIDs  []string
		wantPart bool
	}
	cases := []spec{
		{"cap80 k3", 3, 80, []string{"r040", "r070"}, true},
		{"cap150 k3", 3, 150, []string{"r040", "r070", "r095"}, false},
		{"cap150 k5", 5, 150, []string{"r040", "r070", "r095"}, false},
		{"cap100 k5", 5, 100, []string{"r040", "r070", "r095"}, true},
		{"cap100 k3", 3, 100, []string{"r040", "r070", "r095"}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			backend, store := newHundredDocEnv()
			eng, err := metafilter.NewEngine(backend, store, c.maxFetch)
			if err != nil {
				t.Fatalf("NewEngine: %v", err)
			}
			got, partial, err := eng.Search(nil, c.k, filter)
			if err != nil {
				t.Fatalf("Search: %v", err)
			}
			if partial != c.wantPart {
				t.Errorf("partial = %v, want %v", partial, c.wantPart)
			}
			if fmt.Sprint(ids(got)) != fmt.Sprint(c.wantIDs) {
				t.Errorf("ids = %v, want %v", ids(got), c.wantIDs)
			}
			// 任何一次请求都不得超过 MaxFetch。
			if m := backend.maxRequest(); m > c.maxFetch {
				t.Errorf("backend request %d exceeds MaxFetch %d", m, c.maxFetch)
			}
			// 累计候选不得超过 MaxFetch（库提前看完时除外）。
			total := 0
			for _, n := range backend.requests {
				total += n
			}
			if total > c.maxFetch {
				t.Errorf("fetched %d candidates, exceeds MaxFetch %d", total, c.maxFetch)
			}
		})
	}
}

// 全部文档都没有元数据、条件 x IS NULL：k=5、MaxFetch=3 时
// 只拿到 r001..r003，Partial 为真。
func TestEngineAllNullMetadata(t *testing.T) {
	backend := &fakeBackend{size: 100}
	store := &fakeStore{} // 所有文档都返回空元数据
	eng, err := metafilter.NewEngine(backend, store, 3)
	if err != nil {
		t.Fatal(err)
	}
	f := mustParse(t, "x IS NULL")
	got, partial, err := eng.Search(nil, 5, f)
	if err != nil {
		t.Fatal(err)
	}
	if !partial {
		t.Error("partial must be true when stopped by MaxFetch with insufficient hits")
	}
	want := []string{"r001", "r002", "r003"}
	if fmt.Sprint(ids(got)) != fmt.Sprint(want) {
		t.Errorf("ids = %v, want %v", ids(got), want)
	}
}

// 不论每轮索要多少，结果都必须等于“前 MaxFetch 个候选里满足
// 条件的前 k 个”。这里用多组 k/MaxFetch 与一个朴素参照实现对比。
func TestEngineEquivalentToPrefixFilter(t *testing.T) {
	hitPositions := map[int]bool{40: true, 70: true, 95: true}
	reference := func(k, maxFetch int) []string {
		var out []string
		for rank := 1; rank <= maxFetch && rank <= 100 && len(out) < k; rank++ {
			if hitPositions[rank] {
				out = append(out, fmt.Sprintf("r%03d", rank))
			}
		}
		return out
	}
	for _, maxFetch := range []int{1, 2, 3, 10, 40, 79, 80, 95, 100, 150} {
		for _, k := range []int{1, 2, 3, 5, 10} {
			backend, store := newHundredDocEnv()
			eng, err := metafilter.NewEngine(backend, store, maxFetch)
			if err != nil {
				t.Fatal(err)
			}
			got, _, err := eng.Search(nil, k, hitFilter(t))
			if err != nil {
				t.Fatal(err)
			}
			want := reference(k, maxFetch)
			if fmt.Sprint(ids(got)) != fmt.Sprint(want) {
				t.Errorf("k=%d maxFetch=%d: got %v, want %v", k, maxFetch, ids(got), want)
			}
		}
	}
}

func TestEngineConfigAndArgs(t *testing.T) {
	if _, err := metafilter.NewEngine(&fakeBackend{}, &fakeStore{}, 0); !errors.Is(err, metafilter.ErrBadConfig) {
		t.Errorf("MaxFetch=0: want ErrBadConfig, got %v", err)
	}
	if _, err := metafilter.NewEngine(&fakeBackend{}, &fakeStore{}, -5); !errors.Is(err, metafilter.ErrBadConfig) {
		t.Errorf("MaxFetch=-5: want ErrBadConfig, got %v", err)
	}
	eng, err := metafilter.NewEngine(&fakeBackend{size: 10}, &fakeStore{}, 5)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := eng.Search(nil, 0, hitFilter(t)); err == nil {
		t.Error("k=0 must return an error")
	}
	if _, _, err := eng.Search(nil, -1, hitFilter(t)); err == nil {
		t.Error("negative k must return an error")
	}
}

// 后端报错时原样返回错误，且不返回已凑到的结果。
func TestEngineBackendError(t *testing.T) {
	boom := errors.New("backend boom")
	backend := &fakeBackend{size: 100, failAfter: 1, err: boom}
	store := &fakeStore{hits: map[string]bool{"r001": true}}
	eng, err := metafilter.NewEngine(backend, store, 50)
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := eng.Search(nil, 3, hitFilter(t))
	if !errors.Is(err, boom) {
		t.Errorf("want backend error, got %v", err)
	}
	if got != nil {
		t.Errorf("partial results must not be returned, got %v", got)
	}
}

// 元数据库报错时同样原样返回。
func TestEngineStoreError(t *testing.T) {
	boom := errors.New("store boom")
	backend := &fakeBackend{size: 100}
	eng, err := metafilter.NewEngine(backend, &fakeStore{err: boom}, 50)
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := eng.Search(nil, 3, hitFilter(t))
	if !errors.Is(err, boom) {
		t.Errorf("want store error, got %v", err)
	}
	if got != nil {
		t.Errorf("partial results must not be returned, got %v", got)
	}
}

// Filter 与 Engine 的并发使用必须安全（配合 -race 运行）。
// 每个 goroutine 使用独立的引擎与后端（后端游标是每次检索的
// 状态），但共享同一个 Filter —— 这正是规格要求的并发场景。
func TestConcurrentUse(t *testing.T) {
	filter := hitFilter(t)
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				// 每次检索是一次全新查询，使用全新的后端游标。
				backend, store := newHundredDocEnv()
				eng, err := metafilter.NewEngine(backend, store, 100)
				if err != nil {
					t.Errorf("NewEngine: %v", err)
					return
				}
				got, partial, err := eng.Search(nil, 3, filter)
				if err != nil {
					t.Errorf("Search: %v", err)
					return
				}
				if partial || len(got) != 3 {
					t.Errorf("got %d results, partial=%v", len(got), partial)
					return
				}
				// 同一个 Filter 被多个 goroutine 并发求值。
				_ = filter.Matches(map[string]any{"ok": true})
				_ = filter.Matches(map[string]any{})
			}
		}()
	}
	wg.Wait()
}
