# mcp: инструменты наружу

`mcp.NewServer` отдаёт `tool.Set` по Model Context Protocol. Любой MCP-клиент (Claude Code, MCP Inspector, другой
агент) получает те же инструменты с той же политикой, что и твой агент.

```go
srv := mcp.NewServer(set, policy, User{ID: "u1", Role: "user"}, mcp.Options{
    Name:         "my-daemon",
    Version:      "0.1.0",
    Instructions: "Tools of my daemon, acting as one user.",
    OnEvent:      func(e tool.Event) { log.Println(e) }, // nil — события выбрасываются
})

// stdio: демон как MCP-сервер для локального клиента
err := srv.Run(ctx, &sdk.StdioTransport{})
```

Для HTTP оберни сервер в `sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return srv }, nil)`
из `github.com/modelcontextprotocol/go-sdk/mcp`. Если вызывающие разные, собирай сервер на каждого: вызывающий
задаётся при создании.

## Подключить рантайм приложения

Передай тот же [`tool.Runtime`](tools.md#общий-интерфейс-runtime), который получает агент:

```go
srv := mcp.NewRuntimeServer(runtime, caller, mcp.Options{Name: "my-daemon", Version: "1"})
handler := mcp.NewStatelessHTTPHandler(srv, 128<<10)
```

`NewStatelessHTTPHandler` задаёт лимит тела запроса в байтах и связывает отмену вызова с разрывом HTTP.
Авторизацию доступа к самому серверу и адрес прослушивания задаёт приложение.

Поведение:
- `tools/list` отдаёт снимок каталога для вызывающего, полученный при создании сервера. Для обновления
  этого снимка пересоздай сервер. Права на исполнение проверяются при каждом вызове.
- `tools/call` идёт через `Runtime.Call`, включая вызовы имён, скрытых из списка. Обычный `NewServer`
  подключает `Set.Runtime(policy)`, поэтому решение о вызове по-прежнему принимает `Set.Call`.
- Ошибка приходит как `{"error": код, "message": текст}` с `isError: true`, успех — текстом и в
  `structuredContent`. Прикладной `tool.ResponseError` даёт собственный JSON и `isError: true`.

Обратного направления (подключить чужой MCP-сервер как инструменты агента) пока нет. Это естественный способ
делать плагины на любом языке, когда понадобится.
