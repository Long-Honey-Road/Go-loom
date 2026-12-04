# model: контракт с моделью

Пакет `model` описывает разговор с LLM и ничего не знает о провайдерах. Реализации лежат в подпакетах.

## Типы

| Тип | Что это |
|---|---|
| `Message` | реплика: `Role` (`system`, `user`, `assistant`, `tool`), `Content`; у ассистента — `ToolCalls`, у результата инструмента — `ToolCallID` |
| `ToolCall` | просьба модели вызвать инструмент: `ID`, `Name`, `Arguments` (JSON) |
| `ToolDef` | инструмент, каким его видит модель: имя, описание, JSON Schema аргументов. Обычно его строит `tool.Set.Defs` |
| `Request` | `Messages`, `Tools`, `Format` (ответ строго в JSON по схеме), `ReasoningEffort` на один вызов |
| `Response` | `Message` ассистента, `Usage` (токены промпта и генерации), `FinishReason` |

## Model

```go
type StreamCallbacks struct {
    OnAnswer    func(text string)
    OnReasoning func(text string)
}

type Model interface {
    Chat(ctx context.Context, req Request) (Response, error)
    Stream(ctx context.Context, req Request, callbacks StreamCallbacks) (Response, error)
}
```

`Stream` отдаёт куски текста через `OnAnswer` и, если провайдер прислал рассуждения, через `OnReasoning`.
Обе функции необязательны. Передай `StreamCallbacks{}`, если нужен только итоговый `Response`.
В `Response.Message` остаются текст ответа и собранные вызовы инструментов. Агент пользуется `Stream`, а
`Chat` подходит для одиночных вызовов без колбэков.

`FinishReason` сообщает, почему модель остановилась. Значения loom — `FinishStop` (обычное завершение),
`FinishLength` (лимит токенов), `FinishToolCalls` (вызов инструментов) и `FinishFiltered` (фильтр провайдера).
Пустое значение означает, что причина не указана. Незнакомые значения OpenAI-адаптер сохраняет как есть.

### Ошибки OpenAI-адаптера

- `*model.APIError` содержит HTTP-статус, сообщение провайдера (если доступно), метод и путь запроса, а также
  исходную ошибку SDK. Достать поля можно через `errors.AsType[*model.APIError](err)`.
- `errors.Is(err, model.ErrUnavailable)` срабатывает для 429, 5xx и прочих ошибок SDK, например сетевого сбоя.
  Для 400 и 401 эта проверка возвращает `false`. Отмена и истекший дедлайн контекста сохраняют свои категории
  `context.Canceled` и `context.DeadlineExceeded` без метки `ErrUnavailable`.
- `model.ErrBadResponse` означает, что ответ нельзя использовать. Например, аргументы инструмента содержат
  битый JSON, поток не содержит вариантов ответа или сервер прислал HTML вместо SSE.

**`Format` и инструменты вместе не шлите.** Локальная Qwen при заданном формате не вызывает инструменты.
Сначала ход с инструментами, потом отдельный вызов `Chat` с `Format`.

## Provider: пул моделей

```go
type Provider interface {
    Acquire(ctx context.Context, onWait func()) (m Model, release func(), err error)
}
```

Это интерфейс без реализации в loom. Нужен, когда моделей несколько (своя машина, облако), и у каждой свой лимит
одновременных запросов. Если `Model`, переданная в `agent.New`, реализует ещё и `Provider`, агент:

1. в начале хода вызывает `Acquire` и ждёт свободную модель. Пока ждёт, через `onWait` срабатывает `Stream.Waiting`;
2. держит полученную модель весь ход, чтобы модель не менялась посреди цикла инструментов;
3. отсчитывает таймаут хода с момента получения модели: время в очереди ход не съедает;
4. вызывает `release` в конце хода.

Чтобы пул работал и для одиночных вызовов, пусть он реализует и `Model`: на каждый вызов берёт место и сразу
его отдаёт. Переход на другой эндпоинт при `ErrUnavailable` до первого токена — забота реализации пула.

## openai

`model/openai` — `Model` для любого OpenAI-совместимого `/chat/completions`.

```go
m := openai.New(openai.Config{
    BaseURL:         "http://localhost:11434/v1", // заканчивается на /v1
    Model:           "qwen3.6:35b-a3b",
    APIKey:          "ollama",
    ReasoningEffort: "none", // для Qwen: без рассуждений, вызовы инструментов быстрее
    MaxRetries:      0,      // повторы SDK на 429 и 5xx; 0 — одна попытка
    Temperature:     nil,    // nil — значение модели по умолчанию
})
```

| Поле | Поведение |
|---|---|
| `ReasoningEffort` | уходит как `reasoning_effort`, пустое не отправляется. `Request.ReasoningEffort` перекрывает его на один вызов. Для API, которые не знают этот параметр, оставь пустым |
| `Temperature` | отправляется, только если задана |
| `Format` | уходит как `response_format: json_schema` со `strict: true` |

Стриминг собирает вызовы инструментов из дельт и просит у провайдера счёт токенов (`include_usage`). Текст,
который модель пишет перед вызовом инструмента, приходит в `OnAnswer`, а агент потом вызывает `Stream.Reset`.
Адаптер сохраняет полученный `finish_reason`, если следом идут только пустые кадры или статистика токенов.
Если после него приходит новый текст или фрагмент вызова, для них нужен новый признак завершения.
Поток без итогового `finish_reason` даёт `model.ErrBadResponse`, даже когда аргументы уже составляют валидный JSON.
Частичный текст при ошибке остаётся доступен через `OnAnswer`. Явный `finish_reason: length` возвращает частичный
ответ с признаком обрезки.
Для `OnReasoning` адаптер читает непустую строку из `delta.reasoning_content` или `delta.reasoning` в этом порядке.
`ReasoningEffort` управляет параметром запроса, а `OnReasoning` получает данные, которые сервер действительно прислал.

## Своя модель

Реализуй два метода `Model`. Для проверки контракта собери ход с `agent.New(yourModel)` и сравни с тестами
`model/openai`: туда входят роли сообщений, вызовы инструментов, классификация ошибок и стриминг.
