# User Story 4

- **Summary:** Dono sabe quantas vezes o link foi usado e quando foi o último clique

## Use Case

- **As a** dono de links
- **I want to** ver `click_count` e `last_clicked_at` atualizados nos meus links
- **so that** eu saiba se o link foi usado, sem deixar o redirect mais lento

## Regras (PRD §5 Contador de cliques)

- Só um redirect `302` conta. Respostas `404`, `410` e `503` não contam, e requisições barradas por rate limit também não.
- O clique aparece para o dono em até 1 minuto em operação normal.
- No graceful shutdown, nenhuma contagem pendente se perde.
- Num crash, as contagens que ainda não foram gravadas podem se perder.
- Sob sobrecarga, o redirect rápido tem prioridade e o sistema pode descartar as contagens que excedem.

## Story Flow

Feature nova: não existe contador hoje, então há um diagrama só (sem AS IS/TO BE).

```mermaid
flowchart TD
    V(["Visitante: GET /{code}"]) --> RL{"Middleware de rate limit: dentro do limite?"}
    RL -->|"não"| R429["429 + Retry-After (não conta)"]
    RL -->|"sim"| RES["RedirectHandler chama LinkService.Resolve"]
    RES --> ST{"Resultado do Resolve"}
    ST -->|"404 / 410 / 503"| RNO["Resposta sem contagem"]
    ST -->|"ativo"| REC["ClickCounter.Record(code): envio não bloqueante"]
    REC --> BUF{"Channel de eventos tem espaço?"}
    BUF -->|"não"| DROP1["Descarta o clique (reason=buffer_full)"]
    BUF -->|"sim"| ENQ["Evento code + instante do clique entra no channel"]
    DROP1 --> R302["302 Found para original_url"]
    ENQ --> R302
    ENQ -.->|"assíncrono"| AGG["Agregador: count += 1 e last_at = max(last_at, at) no mapa pendente"]
    AGG --> CAP{"Code novo com mapa no teto CLICK_MAX_PENDING_CODES?"}
    CAP -->|"sim"| DROP2["Descarta o clique (reason=pending_full)"]
    CAP -->|"não"| TICK{"Passou CLICK_FLUSH_INTERVAL ou mapa atingiu CLICK_BATCH_MAX_CODES?"}
    TICK -->|"não"| AGG
    TICK -->|"sim"| Q{"Fila de lotes tem espaço?"}
    Q -->|"não: mantém o mapa e segue somando"| AGG
    Q -->|"sim"| FW["Flush worker: UPDATE em lote via IncrementClicks"]
    FW --> OK{"UPDATE terminou dentro de CLICK_FLUSH_TIMEOUT?"}
    OK -->|"não"| DROP3["Descarta o lote (reason=flush_error) + log warn"]
    OK -->|"sim"| PG[("Postgres: click_count += n, last_clicked_at = GREATEST")]
    PG --> OWN["Dono consulta o link (story 5): lê click_count e last_clicked_at do Postgres"]
    SIG(["SIGTERM"]) --> SHUT["http.Server.Shutdown: para de aceitar e espera requisições em voo"]
    SHUT --> DRAIN["ClickCounter.Shutdown: drena channel, mapa pendente e fila de lotes"]
    DRAIN --> PG
    DRAIN --> EXIT(["Instância sai"])

    classDef ok fill:#90EE90,stroke:#333,stroke-width:2px,color:darkgreen
    classDef step fill:#87CEEB,stroke:#333,stroke-width:2px,color:darkblue
    classDef decision fill:#FFD700,stroke:#333,stroke-width:2px,color:black
    classDef drop fill:#FFB6C1,stroke:#DC143C,stroke-width:2px,color:black
    classDef data fill:#E6E6FA,stroke:#333,stroke-width:2px,color:darkblue

    class R302,OWN,EXIT ok
    class V,RES,REC,ENQ,AGG,FW,SIG,SHUT,DRAIN step
    class RL,ST,BUF,CAP,TICK,Q,OK decision
    class R429,RNO,DROP1,DROP2,DROP3 drop
    class PG data
```

## Acceptance Criteria

### Cenário: redirect 302 conta clique
- **Dado:** um link ativo com `click_count = 0`
- **Quando:** um visitante recebe `302` nesse link
- **Então:** em até 1 minuto, o dono vê `click_count = 1` e `last_clicked_at` preenchido

```mermaid
sequenceDiagram
    autonumber
    actor Visitante
    participant TR as Traefik
    participant RL as Middleware de rate limit
    participant RH as RedirectHandler
    participant LS as LinkService
    participant CC as ClickCounter
    participant AG as Agregador
    participant FW as Flush worker
    participant PG as Postgres
    actor Dono
    participant LH as Handler de links (story 5)

    Visitante->>TR: GET /{code}
    TR->>RL: GET /{code} com X-Forwarded-For
    RL->>RH: dentro do limite
    RH->>LS: Resolve(ctx, code)
    LS-->>RH: link ativo com original_url
    RH->>CC: Record(code)
    CC->>AG: evento code + at=now() no channel (select não bloqueante)
    CC-->>RH: retorna na hora
    RH-->>Visitante: 302 Found, Location = original_url
    Note over AG: pending[code] = count 1, last_at = at
    AG->>FW: no tick de CLICK_FLUSH_INTERVAL entrega o lote com code, 1, at
    FW->>PG: IncrementClicks(codes, deltas, last_ats)
    PG-->>FW: 1 linha atualizada (click_count = 1, last_clicked_at = at)
    Dono->>LH: consulta o link
    LH->>PG: SELECT do link do dono
    PG-->>LH: click_count = 1, last_clicked_at = at
    LH-->>Dono: 200 com click_count = 1 e last_clicked_at preenchido
```

### Cenário: N cliques em operação normal
- **Dado:** um link ativo e o sistema sem sobrecarga e sem crash
- **Quando:** 100 visitantes recebem `302` nesse link, distribuídos entre as instâncias
- **Então:** em até 1 minuto, o dono vê `click_count = 100`

```mermaid
sequenceDiagram
    autonumber
    actor Visitantes as 100 visitantes
    participant TR as Traefik
    participant CA as Instância A (RedirectHandler + ClickCounter)
    participant CB as Instância B (RedirectHandler + ClickCounter)
    participant PG as Postgres
    actor Dono

    Visitantes->>TR: 100 GET /{code}
    TR->>CA: 60 requisições
    TR->>CB: 40 requisições
    CA-->>Visitantes: 60 respostas 302
    CB-->>Visitantes: 40 respostas 302
    Note over CA: agregador local soma pending[code] = 60
    Note over CB: agregador local soma pending[code] = 40
    CA->>PG: IncrementClicks com delta 60 (UPDATE aditivo)
    PG-->>CA: click_count = 60
    CB->>PG: IncrementClicks com delta 40 (espera o lock da linha)
    PG-->>CB: click_count = 100
    Dono->>PG: consulta o link (story 5)
    PG-->>Dono: click_count = 100, em até 1 minuto
```

### Cenário: respostas que não são 302 não contam
- **Dado:** um link expirado (410), um link deletado (404) e um visitante barrado por rate limit (429)
- **Quando:** essas requisições acontecem
- **Então:** o `click_count` dos links não muda

Link expirado (`410`):

```mermaid
sequenceDiagram
    autonumber
    actor Visitante
    participant RL as Middleware de rate limit
    participant RH as RedirectHandler
    participant LS as LinkService
    participant CC as ClickCounter

    Visitante->>RL: GET /{code}
    RL->>RH: dentro do limite
    RH->>LS: Resolve(ctx, code)
    LS-->>RH: status expired
    RH-->>Visitante: 410 com mensagem curta (story 3)
    Note over RH,CC: Record não é chamado, click_count não muda
```

Link deletado (`404`):

```mermaid
sequenceDiagram
    autonumber
    actor Visitante
    participant RL as Middleware de rate limit
    participant RH as RedirectHandler
    participant LS as LinkService
    participant CC as ClickCounter

    Visitante->>RL: GET /{code}
    RL->>RH: dentro do limite
    RH->>LS: Resolve(ctx, code)
    LS-->>RH: status deleted
    RH-->>Visitante: 404 com mensagem curta (story 3)
    Note over RH,CC: Record não é chamado, click_count não muda
```

Visitante barrado por rate limit (`429`):

```mermaid
sequenceDiagram
    autonumber
    actor Visitante
    participant RL as Middleware de rate limit
    participant RD as Redis
    participant RH as RedirectHandler
    participant CC as ClickCounter

    Visitante->>RL: GET /{code}
    RL->>RD: token bucket rl:redirect:{ip}
    RD-->>RL: sem token
    RL-->>Visitante: 429 com Retry-After
    Note over RH,CC: o handler não roda, Record não é chamado, click_count não muda
```

### Cenário: graceful shutdown não perde contagem
- **Dado:** existem contagens recebidas e ainda não gravadas
- **Quando:** uma instância recebe o sinal de desligamento normal
- **Então:** todas as contagens pendentes são gravadas antes de a instância sair

```mermaid
sequenceDiagram
    autonumber
    participant DK as Docker
    participant MN as main (cmd/api)
    participant HS as http.Server
    participant CC as ClickCounter
    participant AG as Agregador
    participant FW as Flush workers
    participant PG as Postgres

    DK->>MN: SIGTERM
    MN->>HS: Shutdown(ctx HTTP_SHUTDOWN_TIMEOUT)
    HS-->>MN: requisições em voo concluídas, nenhum Record novo
    MN->>CC: Shutdown(ctx CLICK_SHUTDOWN_TIMEOUT)
    CC->>AG: close(stop)
    AG->>AG: drena o channel de eventos até ficar vazio (sem teto de mapa)
    AG->>FW: entrega o mapa pendente inteiro (envio bloqueante)
    AG->>FW: close(batches)
    FW->>PG: IncrementClicks de todos os lotes restantes
    PG-->>FW: linhas atualizadas
    FW-->>CC: workers terminam (WaitGroup zerado)
    CC-->>MN: nil, log info com clicks gravados no drain
    MN->>MN: fecha pool do Postgres e cliente Redis
    MN-->>DK: sai com código 0
```

### Cenário: sobrecarga não deixa o redirect mais lento
- **Dado:** o sistema recebe mais cliques do que consegue gravar, ou o Postgres está lento
- **Quando:** os visitantes acessam links ativos
- **Então:** os visitantes continuam recebendo `302` dentro da meta de latência, e o sistema pode descartar as contagens que excedem

Channel de eventos cheio:

```mermaid
sequenceDiagram
    autonumber
    actor Visitante
    participant RH as RedirectHandler
    participant CC as ClickCounter
    participant MT as Métricas Prometheus

    Visitante->>RH: GET /{code} (link ativo)
    RH->>CC: Record(code)
    CC->>CC: select cai no default porque o channel está cheio
    CC->>MT: shortener_clicks_dropped_total reason=buffer_full +1
    CC-->>RH: retorna na hora, sem esperar
    RH-->>Visitante: 302 Found dentro da meta de latência
```

Postgres lento:

```mermaid
sequenceDiagram
    autonumber
    actor Visitante
    participant RH as RedirectHandler
    participant CC as ClickCounter
    participant AG as Agregador
    participant FW as Flush workers
    participant PG as Postgres
    participant MT as Métricas Prometheus

    FW->>PG: IncrementClicks (lento, ocupa os 2 workers)
    Visitante->>RH: GET /{code} (link ativo)
    RH->>CC: Record(code)
    CC->>AG: evento no channel
    CC-->>RH: retorna na hora
    RH-->>Visitante: 302 Found sem esperar o Postgres
    AG->>AG: tick, mas a fila de lotes está cheia
    AG->>MT: shortener_click_flush_backpressure_total +1
    AG->>AG: mantém o mesmo mapa e segue somando (teto CLICK_MAX_PENDING_CODES)
    PG-->>FW: timeout em CLICK_FLUSH_TIMEOUT
    FW->>MT: shortener_clicks_dropped_total reason=flush_error += clicks do lote
```

## Implementation Details

- Classes/modules:
  - **`ClickCounter`** (novo, camada de service): recebe cliques, agrega por `code` em memória e grava em lote no Postgres com um pequeno pool de flush workers. Dono do drain no shutdown. Serve AC1, AC2, AC4, AC5.
  - **`ClickRecorder`** (nova interface, camada de service): só `Record(code)`. O `RedirectHandler` depende dela, não do `ClickCounter` concreto, para os testes do handler usarem um fake. Serve AC1, AC3.
  - **`ClickStore`** (nova interface, camada de service) implementada por **`LinkRepository`** (existente/da story 2, camada de repository) com o novo método `IncrementClicks`. Serve AC1, AC2.
  - **Query sqlc `IncrementClicks`** (nova): um `UPDATE ... FROM unnest(...)` aditivo por lote. Serve AC1, AC2.
  - **`RedirectHandler`** (da story 3, camada de handler): chama `Record(code)` só no ramo que responde `302`. Serve AC1, AC3.
  - **`ClickCounterConfig`** (novo, em config): lê as envs do contador e valida. Serve AC1 (limite de 1 minuto), AC5.
  - **`ClickMetrics`** (novo): counters, gauge e histogramas Prometheus do contador. Serve AC5 e a observabilidade.
  - **`main` de `cmd/api`** (existente): cria e inicia o `ClickCounter`, e no `SIGTERM` chama `http.Server.Shutdown` e depois `ClickCounter.Shutdown`. Serve AC4.

- Decisões que resolvem os 🔧 da story:
  - **`last_clicked_at` guarda o instante do clique**, não o da gravação em lote. A story pede "quando foi o último clique", e capturar `time.Now()` no `Record` custa quase nada. O agregador guarda `max(at)` por `code`, e o `UPDATE` usa `GREATEST(last_clicked_at, novo)`, então um lote atrasado de outra instância nunca faz o valor voltar no tempo. O valor fica em UTC, com precisão de microssegundo (a do `timestamptz`).
  - **Tamanhos e intervalos** (todos por env, com estes defaults):

    | Env | Default | Motivo |
    |---|---|---|
    | `CLICK_BUFFER_SIZE` | `10000` | cerca de 4 s de folga a 2.500 req/s por instância (5.000 req/s em 2 instâncias) |
    | `CLICK_FLUSH_INTERVAL` | `5s` | com o timeout, o pior caso normal fica em ~13 s, bem abaixo de 1 min |
    | `CLICK_BATCH_MAX_CODES` | `1000` | codes distintos por `UPDATE`; também dispara flush antes do tick |
    | `CLICK_MAX_PENDING_CODES` | `100000` | teto de memória do mapa quando o Postgres está lento |
    | `CLICK_FLUSH_WORKERS` | `2` | no máximo 2 conexões do pool ocupadas pelo contador |
    | `CLICK_FLUSH_TIMEOUT` | `3s` | um `UPDATE` lento não prende o worker para sempre |
    | `CLICK_SHUTDOWN_TIMEOUT` | `15s` | tempo máximo do drain no shutdown |

    Validação no startup: todos > 0, `CLICK_FLUSH_INTERVAL` entre `1s` e `30s`, e `CLICK_FLUSH_TIMEOUT < CLICK_FLUSH_INTERVAL`. Com isso, `intervalo + timeout + 1 intervalo de backpressure` fica sempre abaixo de 60 s em operação normal.

- Interface:
  ```go
  // service
  type ClickRecorder interface {
      Record(code string)
  }

  type ClickStore interface {
      IncrementClicks(ctx context.Context, batch []repository.ClickDelta) error
  }

  func NewClickCounter(store ClickStore, cfg config.ClickCounterConfig, log *slog.Logger, m *ClickMetrics) *ClickCounter
  func (c *ClickCounter) Start()                              // sobe agregador + CLICK_FLUSH_WORKERS workers
  func (c *ClickCounter) Record(code string)                  // nunca bloqueia
  func (c *ClickCounter) Shutdown(ctx context.Context) error  // drena tudo; erro só se ctx vencer

  // repository
  type ClickDelta struct {
      Code   string
      Count  int64
      LastAt time.Time
  }

  func (r *LinkRepository) IncrementClicks(ctx context.Context, batch []ClickDelta) error
  ```

- API contract: esta story não cria endpoint. Os campos saem nas respostas de listagem e detalhe da story 5:
  - `click_count`: inteiro ≥ 0.
  - `last_clicked_at`: string RFC 3339 em UTC, ou `null` se o link nunca teve clique.

- Code samples:
  - `ClickCounter`: estrutura e `Record` (AC1, AC5):
    ```go
    type clickEvent struct {
        code string
        at   time.Time
    }

    type ClickCounter struct {
        cfg     config.ClickCounterConfig
        store   ClickStore
        events  chan clickEvent              // cap CLICK_BUFFER_SIZE
        batches chan []repository.ClickDelta // cap CLICK_FLUSH_WORKERS
        stop    chan struct{}
        aggDone chan struct{}
        workers sync.WaitGroup
        now     func() time.Time // injetável nos testes
        log     *slog.Logger
        m       *ClickMetrics
    }

    func (c *ClickCounter) Record(code string) {
        select {
        case c.events <- clickEvent{code: code, at: c.now().UTC()}:
            c.m.Recorded.Inc()
        default: // channel cheio: o redirect tem prioridade
            c.m.Dropped.WithLabelValues("buffer_full").Inc()
        }
    }
    ```
  - `ClickCounter`: agregador (AC1, AC2, AC4, AC5):
    ```go
    func (c *ClickCounter) aggregate() {
        defer close(c.aggDone)
        pending := make(map[string]*repository.ClickDelta)
        ticker := time.NewTicker(c.cfg.FlushInterval)
        defer ticker.Stop()

        for {
            select {
            case ev := <-c.events:
                c.add(pending, ev, true)
                // só tenta pelo tamanho se a fila tiver vaga, para não montar slice a cada evento
                if len(pending) >= c.cfg.BatchMaxCodes && len(c.batches) < cap(c.batches) {
                    pending = c.tryHandOff(pending)
                }
            case <-ticker.C:
                pending = c.tryHandOff(pending)
            case <-c.stop:
                for drained := false; !drained; { // HTTP já parou: nenhum Record novo
                    select {
                    case ev := <-c.events:
                        c.add(pending, ev, false) // no shutdown não há teto
                    default:
                        drained = true
                    }
                }
                if len(pending) > 0 {
                    c.batches <- toSlice(pending) // bloqueante: no shutdown nada é descartado
                }
                close(c.batches)
                return
            }
        }
    }

    func (c *ClickCounter) add(pending map[string]*repository.ClickDelta, ev clickEvent, capped bool) {
        d, ok := pending[ev.code]
        if !ok {
            if capped && len(pending) >= c.cfg.MaxPendingCodes {
                c.m.Dropped.WithLabelValues("pending_full").Inc()
                return
            }
            d = &repository.ClickDelta{Code: ev.code}
            pending[ev.code] = d
        }
        d.Count++
        if ev.at.After(d.LastAt) {
            d.LastAt = ev.at
        }
    }

    func (c *ClickCounter) tryHandOff(pending map[string]*repository.ClickDelta) map[string]*repository.ClickDelta {
        if len(pending) == 0 {
            return pending
        }
        select {
        case c.batches <- toSlice(pending):
            c.m.PendingCodes.Set(0)
            return make(map[string]*repository.ClickDelta, len(pending))
        default: // workers ocupados (Postgres lento): segue somando no mesmo mapa
            c.m.FlushBackpressure.Inc()
            c.m.PendingCodes.Set(float64(len(pending)))
            return pending
        }
    }
    ```
  - `ClickCounter`: flush worker (AC1, AC2, AC5):
    ```go
    func (c *ClickCounter) flushWorker() {
        defer c.workers.Done()
        for batch := range c.batches {
            // ordem fixa de lock entre instâncias, para reduzir deadlock
            sort.Slice(batch, func(i, j int) bool { return batch[i].Code < batch[j].Code })
            for _, chunk := range chunks(batch, c.cfg.BatchMaxCodes) {
                c.flush(chunk)
            }
        }
    }

    func (c *ClickCounter) flush(chunk []repository.ClickDelta) {
        ctx, cancel := context.WithTimeout(context.Background(), c.cfg.FlushTimeout)
        defer cancel()

        start := time.Now()
        err := c.store.IncrementClicks(ctx, chunk)
        if isDeadlock(err) { // SQLSTATE 40P01: uma nova tentativa
            err = c.store.IncrementClicks(ctx, chunk)
        }
        c.m.FlushDuration.Observe(time.Since(start).Seconds())
        c.m.FlushBatchCodes.Observe(float64(len(chunk)))

        clicks := sumCounts(chunk)
        if err != nil {
            c.m.Dropped.WithLabelValues("flush_error").Add(float64(clicks))
            c.log.Warn("click flush failed", "codes", len(chunk), "clicks", clicks, "err", err)
            return
        }
        c.m.Flushed.Add(float64(clicks))
    }
    ```
  - `ClickCounter`: `Start` e `Shutdown` (AC4):
    ```go
    func (c *ClickCounter) Start() {
        go c.aggregate()
        for i := 0; i < c.cfg.FlushWorkers; i++ {
            c.workers.Add(1)
            go c.flushWorker()
        }
    }

    func (c *ClickCounter) Shutdown(ctx context.Context) error {
        close(c.stop)
        done := make(chan struct{})
        go func() {
            <-c.aggDone
            c.workers.Wait()
            close(done)
        }()
        select {
        case <-done:
            return nil
        case <-ctx.Done():
            return fmt.Errorf("click counter drain: %w", ctx.Err())
        }
    }
    ```
  - Query sqlc `IncrementClicks` (AC1, AC2):
    ```sql
    -- name: IncrementClicks :exec
    UPDATE links AS l
    SET click_count     = l.click_count + v.delta,
        last_clicked_at = GREATEST(l.last_clicked_at, v.last_at) -- GREATEST ignora NULL
    FROM unnest(
        sqlc.arg(codes)::text[],
        sqlc.arg(deltas)::bigint[],
        sqlc.arg(last_ats)::timestamptz[]
    ) AS v(code, delta, last_at)
    WHERE l.code = v.code;
    ```
  - `LinkRepository.IncrementClicks` (AC1, AC2):
    ```go
    func (r *LinkRepository) IncrementClicks(ctx context.Context, batch []ClickDelta) error {
        p := db.IncrementClicksParams{
            Codes:   make([]string, len(batch)),
            Deltas:  make([]int64, len(batch)),
            LastAts: make([]pgtype.Timestamptz, len(batch)),
        }
        for i, d := range batch {
            p.Codes[i], p.Deltas[i] = d.Code, d.Count
            p.LastAts[i] = pgtype.Timestamptz{Time: d.LastAt, Valid: true}
        }
        return r.q.IncrementClicks(ctx, p)
    }
    ```
  - `RedirectHandler`: ponto único de contagem (AC1, AC3). O resto do handler é da story 3:
    ```go
    // ...404 / 410 / 503 já retornaram acima, sem contar (story 3)
    h.clicks.Record(code)
    http.Redirect(w, r, res.OriginalURL, http.StatusFound)
    ```
  - `main` de `cmd/api`: ordem do shutdown (AC4):
    ```go
    clicks := service.NewClickCounter(linkRepo, cfg.Clicks, logger, clickMetrics)
    clicks.Start()
    // ... monta router com RedirectHandler{clicks: clicks, ...} e sobe srv

    <-sigCtx.Done() // SIGTERM / SIGINT
    httpCtx, cancelHTTP := context.WithTimeout(context.Background(), cfg.HTTPShutdownTimeout)
    defer cancelHTTP()
    if err := srv.Shutdown(httpCtx); err != nil {
        logger.Error("http shutdown", "err", err)
    }
    // só depois do HTTP parado: garante que não chega Record novo
    clickCtx, cancelClicks := context.WithTimeout(context.Background(), cfg.Clicks.ShutdownTimeout)
    defer cancelClicks()
    if err := clicks.Shutdown(clickCtx); err != nil {
        logger.Error("click counter drain incomplete", "err", err)
    }
    pool.Close()
    redisClient.Close()
    ```

- Data/schema:
  - Sem tabela nova. Usa as colunas de `links` do baseline: `click_count BIGINT NOT NULL DEFAULT 0 CHECK (click_count >= 0)` e `last_clicked_at TIMESTAMPTZ NULL`. Elas entram na migration goose que cria `links`. Se essa migration não as tiver, esta story adiciona uma migration goose com as duas colunas.
  - O `UPDATE` usa o índice único de `links.code`. Não precisa de índice novo.
  - O `UPDATE` não filtra por `deleted_at` nem por `expires_at`: o clique valeu no momento do `302`, então conta mesmo se o link for deletado antes do flush.
  - O payload em cache `link:{code}` **não** guarda `click_count` nem `last_clicked_at`. O flush não mexe no Redis, e não precisa invalidar nada.

- Error handling:
  - Channel cheio → descarta o clique e incrementa `shortener_clicks_dropped_total{reason="buffer_full"}`. Não loga por clique, porque isso viraria um flood de log sob sobrecarga (AC5).
  - Mapa pendente no teto → descarta só codes novos (`reason="pending_full"`). Codes que já estão no mapa continuam somando (AC5).
  - Fila de lotes cheia → não descarta. O agregador mantém o mapa e tenta de novo no próximo tick, com `shortener_click_flush_backpressure_total` (AC5).
  - Erro ou timeout no `UPDATE` → descarta o lote, com `reason="flush_error"` somando os cliques do lote e um `slog.Warn` com o número de codes e de cliques. Não há retry, além de 1 retry para deadlock (`40P01`). O PRD aceita perda com o Postgres lento ou fora. Isso também cobre o caso da story 3 em que o Postgres está fora e o cache continua servindo `302`.
  - `Shutdown` com o contexto vencido → retorna erro. O `main` loga em `Error` e sai do mesmo jeito. Fora isso, o drain não descarta nada (AC4).

- Dependencies/integration points:
  - **Story 3** (`RedirectHandler`, `LinkService.Resolve`): chama `Record` só no ramo `302`. `404`, `410` e `503` retornam antes.
  - **Story 9** (middleware de rate limit): roda antes do handler. Um `429` nunca chega ao `Record` (AC3).
  - **Story 5** (listagem e detalhe): lê `click_count` e `last_clicked_at` do Postgres, não do cache `link:{code}`.
  - **Story 2** (migration de `links`): cria as colunas do contador.
  - **Story 7** (delete e restore): não zera nem altera o contador. Um clique anterior ao delete, gravado depois dele, ainda conta.
  - **docker compose**: `stop_grace_period` das instâncias da API ≥ `HTTP_SHUTDOWN_TIMEOUT + CLICK_SHUTDOWN_TIMEOUT` (ex.: `30s`). Sem isso, o Docker manda `SIGKILL` no meio do drain.

- Non-functional requirements:
  - **Latência do redirect:** `Record` faz só um `select` não bloqueante, sem alocação além do evento, sem I/O e sem lock compartilhado. O agregador é uma única goroutine dona do mapa, então o mapa não precisa de mutex. O load test da story 3 (k6, 5.000 req/s) roda com o contador ligado.
  - **Pool do Postgres:** no máximo `CLICK_FLUSH_WORKERS` (2) conexões usadas pelo contador. O pool pgx precisa de `max_conns` com folga para os cache misses do redirect e para a API do dono.
  - **Memória:** limitada por `CLICK_BUFFER_SIZE` eventos mais `CLICK_MAX_PENDING_CODES` entradas no mapa (algumas dezenas de MB no pior caso).
  - **Concorrência entre instâncias:** o `UPDATE` aditivo com lock de linha soma corretamente (AC2). A ordem por `code` no lote reduz deadlock, e o `GREATEST` deixa `last_clicked_at` monotônico.
  - **Testabilidade (meta de 100% de cobertura):** `now` é injetável, e `ClickStore` tem fake em memória. Os testes unitários cobrem agregação, teto, backpressure, `flush_error` e drain. Um teste de integração sobe duas instâncias de `ClickCounter` contra o mesmo Postgres e checa `click_count = N` (AC2).

- Observability:
  - Métricas, todas com prefixo `shortener_`:
    - `shortener_clicks_recorded_total`: counter.
    - `shortener_clicks_flushed_total`: counter, soma dos deltas gravados.
    - `shortener_clicks_dropped_total{reason="buffer_full|pending_full|flush_error"}`: counter.
    - `shortener_click_flush_backpressure_total`: counter.
    - `shortener_click_flush_duration_seconds`: histogram.
    - `shortener_click_flush_batch_codes`: histogram.
    - `shortener_click_buffer_len`: gauge com `len(events)`, atualizado no tick.
    - `shortener_click_pending_codes`: gauge.
  - Logs `slog` JSON:
    - `Warn` em falha de flush.
    - `Info` no fim do drain, com cliques gravados e duração.
    - `Error` se o drain não terminou no prazo.
  - Alertas sugeridos:
    - `rate(shortener_clicks_dropped_total[5m]) > 0`: contagem perdida.
    - p99 de `shortener_click_flush_duration_seconds` > `CLICK_FLUSH_TIMEOUT`: Postgres lento para o contador.
