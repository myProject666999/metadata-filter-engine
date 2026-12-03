# metadata-filter-engine

向量检索前后的元数据过滤引擎，Go 1.27、仅标准库，包名 `metafilter`。

- `metafilter/lexer.go`、`parser.go`：表达式词法与递归下降解析，
  `Parse` 返回 `*Filter` 或 `*ParseError`（`Col` 为从 1 开始的字符列号）。
- `metafilter/value.go`、`ast.go`：三值逻辑（真/假/未知）求值，
  `Filter.Matches` 只在结果为真时返回真。
- `metafilter/engine.go`：`Engine` 结合向量后端与元数据库，
  请求量逐轮翻倍、以 `MaxFetch` 为硬上限，结果带 `Partial` 标记。
- `DESIGN.md`：三值逻辑下 NOT 与 `!=` 为何一致，以及补齐候选时
  的后端成本控制。

## 快速示例

```go
f, err := metafilter.Parse("NOT lang = 'zh' AND year >= 2020")
if err != nil {
    var pe *metafilter.ParseError
    errors.As(err, &pe)
    log.Fatal(pe.Col)
}
f.Matches(map[string]any{"lang": "en", "year": 2021}) // true

eng, _ := metafilter.NewEngine(backend, store, 100)
results, partial, err := eng.Search(queryVector, 10, f)
```

## 测试

```sh
go test ./...
go test -race ./...
```
