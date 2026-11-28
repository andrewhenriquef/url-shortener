# User Story 3

- **Summary:** Visitante chega rápido ao destino certo, ou recebe uma resposta clara quando o link não vale mais

## Use Case

- **As a** visitante que clica num link curto
- **I want to** acessar `/{code}` e ser levado ao destino
- **so that** eu chegue rápido ao conteúdo divulgado, ou saiba logo que o link expirou ou não existe

## Story Flow

Feature nova (não há fluxo de redirect existente), por isso um diagrama único, sem AS IS/TO BE.

```mermaid
flowchart TD
    V(["Visitante: GET /{code}"]) --> TR["Traefik"]
    TR --> RIP["Middleware ClientIP: resolve o IP do visitante"]
    RIP --> RL{"RateLimiter: tem token em rl:redirect:{ip}?"}
    RL -->|"sem token"| R429["429 rate_limited + Retry-After"]
    RL -->|"com token, ou Redis fora (fail open)"| FMT{"code é base62 com 7 caracteres?"}
    FMT -->|"não"| NF1["404 link_not_found"]
    FMT -->|"sim"| LK["LinkCache.Lookup: link:{code} + user:{owner_id}:status"]
    LK -->|"link e status do dono no cache"| EV{"deletado ou dono não ativo?"}
    LK -->|"falta link ou status"| DB["LinkRepository.GetForRedirect: links JOIN users"]
    LK -->|"Redis com erro ou timeout"| DB
    DB -->|"sem linha"| NF2["404 link_not_found"]
    DB -->|"erro ou timeout"| R503["503 service_unavailable + Retry-After"]
    DB -->|"encontrado"| POP["LinkCache.Populate, só se o Redis respondeu: SET link:{code} com TTL, SET NX user:{id}:status"]
    POP --> EV
    EV -->|"sim"| NF3["404 link_not_found"]
    EV -->|"não"| EXP{"agora >= expires_at?"}
    EXP -->|"sim"| R410["410 link_expired"]
    EXP -->|"não"| R302["302, Location = original_url"]
    R302 --> CC["ClickCounter.Record(code), sem bloquear"]

    classDef decision fill:#FFD700,stroke:#333,stroke-width:2px,color:black
    classDef step fill:#87CEEB,stroke:#333,stroke-width:2px,color:darkblue
    classDef data fill:#E6E6FA,stroke:#333,stroke-width:2px,color:darkblue
    classDef ok fill:#90EE90,stroke:#333,stroke-width:2px,color:darkgreen
    classDef fail fill:#FFB6C1,stroke:#DC143C,stroke-width:2px,color:black

    class RL,FMT,EV,EXP decision
    class V,TR,RIP,CC step
    class LK,DB,POP data
    class R302 ok
    class R429,NF1,NF2,NF3,R503,R410 fail
```

## Regras (PRD §5 Redirect)

- Ordem de avaliação (vence a primeira condição verdadeira):
  1. link inexistente, deletado (pelo dono ou pelo admin) ou de dono revogado → `404`;
  2. link expirado (`agora ≥ expires_at`) → `410`;
  3. link ativo → `302`.
- O `404` e o `410` levam uma mensagem curta em texto/JSON, sem página HTML.
- Mudanças de estado valem na requisição seguinte, em qualquer instância.
- Com o Redis fora, o redirect consulta o Postgres. A garantia é o status correto, sem meta de latência.
- Com o Postgres fora, o redirect usa o cache. Um link que não está no cache recebe `503`, nunca um `404` falso.
- Meta: p99 < 100ms a 5.000 req/s (ver PRD §6).

## Acceptance Criteria

### Cenário: link ativo redireciona
- **Dado:** um link ativo para `https://exemplo.com`
- **Quando:** o visitante acessa `/{code}`
- **Então:** recebe `302` com destino `https://exemplo.com`

```mermaid
sequenceDiagram
    actor Visitante
    participant TR as Traefik
    participant MW as ClientIP + RateLimit
    participant RH as RedirectHandler
    participant LS as LinkService
    participant LC as LinkCache (Redis)
    participant CC as ClickCounter
    Visitante->>TR: GET /aB3dE9x
    TR->>MW: encaminha com X-Forwarded-For
    MW->>RH: IP real resolvido, token de rl:redirect:{ip} consumido
    RH->>RH: validCode("aB3dE9x") ok
    RH->>LS: Resolve(ctx, "aB3dE9x")
    LS->>LC: Lookup(ctx, "aB3dE9x")
    LC-->>LS: link (owner_id, original_url, expires_at, deleted=false) + status do dono active
    LS->>LS: Decide(now): não deletado, dono ativo, now antes de expires_at
    LS-->>RH: target https://exemplo.com
    RH-->>TR: 302, Location = https://exemplo.com, Cache-Control no-store
    RH->>CC: Record("aB3dE9x") sem bloquear
    TR-->>Visitante: 302 para https://exemplo.com
```

### Cenário: link expirado responde 410
- **Dado:** um link com `expires_at` no passado
- **Quando:** o visitante acessa `/{code}`
- **Então:** recebe `410` com uma mensagem curta dizendo que o link expirou

```mermaid
sequenceDiagram
    actor Visitante
    participant TR as Traefik
    participant RH as RedirectHandler
    participant LS as LinkService
    participant LC as LinkCache (Redis)
    Visitante->>TR: GET /aB3dE9x
    TR->>RH: requisição (ClientIP e RateLimit já aplicados)
    RH->>LS: Resolve(ctx, "aB3dE9x")
    LS->>LC: Lookup(ctx, "aB3dE9x")
    LC-->>LS: link (deleted=false, expires_at no passado) + status do dono active
    LS->>LS: Decide(now): não deletado, dono ativo, now >= expires_at
    LS-->>RH: ErrLinkExpired
    RH-->>TR: 410, JSON error.code = link_expired, message = link expirado
    TR-->>Visitante: 410 com mensagem curta
    Note over RH: ClickCounter não é chamado
```

### Cenário: link no instante exato da expiração já está expirado
- **Dado:** um link cujo `expires_at` é agora
- **Quando:** o visitante acessa `/{code}`
- **Então:** recebe `410`

```mermaid
sequenceDiagram
    actor Visitante
    participant RH as RedirectHandler
    participant LS as LinkService
    participant CK as Clock
    participant LC as LinkCache (Redis)
    Visitante->>RH: GET /aB3dE9x
    RH->>LS: Resolve(ctx, "aB3dE9x")
    LS->>LC: Lookup(ctx, "aB3dE9x")
    LC-->>LS: link com expires_at = T (precisão de microssegundo) + status active
    LS->>CK: Now()
    CK-->>LS: T (igual a expires_at)
    LS->>LS: Decide(T): now.Before(expires_at) é falso, logo expirado
    LS-->>RH: ErrLinkExpired
    RH-->>Visitante: 410 link_expired
```

### Cenário: code inexistente responde 404
- **Dado:** não existe link com o code informado
- **Quando:** o visitante acessa `/{code}`
- **Então:** recebe `404` com uma mensagem curta de não encontrado

```mermaid
sequenceDiagram
    actor Visitante
    participant RH as RedirectHandler
    participant LS as LinkService
    participant LC as LinkCache (Redis)
    participant LR as LinkRepository (Postgres)
    Visitante->>RH: GET /Zz9Yy8W
    RH->>LS: Resolve(ctx, "Zz9Yy8W")
    LS->>LC: Lookup(ctx, "Zz9Yy8W")
    LC-->>LS: miss (link:{code} ausente)
    LS->>LR: GetForRedirect(ctx com REDIRECT_DB_TIMEOUT, "Zz9Yy8W")
    LR-->>LS: repository.ErrNotFound (pgx.ErrNoRows)
    LS-->>RH: ErrLinkNotFound
    RH-->>Visitante: 404, JSON error.code = link_not_found, message = link não encontrado
    Note over LS,LC: code inexistente não é gravado no cache
```

### Cenário: link deletado responde 404
- **Dado:** um link deletado pelo dono ou pelo admin
- **Quando:** o visitante acessa `/{code}`
- **Então:** recebe `404`

```mermaid
sequenceDiagram
    actor Visitante
    participant RH as RedirectHandler
    participant LS as LinkService
    participant LC as LinkCache (Redis)
    participant LR as LinkRepository (Postgres)
    Visitante->>RH: GET /aB3dE9x
    RH->>LS: Resolve(ctx, "aB3dE9x")
    LS->>LC: Lookup(ctx, "aB3dE9x")
    LC-->>LS: miss (o delete fez DEL link:{code})
    LS->>LR: GetForRedirect(ctx, "aB3dE9x")
    LR-->>LS: linha com deleted = true (deleted_by owner ou admin), owner_status active
    LS->>LC: Populate(code, entrada com d=true, active)
    LC-->>LS: OK
    LS->>LS: Decide(now): deletado
    LS-->>RH: ErrLinkNotFound
    RH-->>Visitante: 404 link_not_found
```

### Cenário: deletado e expirado responde 404
- **Dado:** um link deletado e com `expires_at` no passado
- **Quando:** o visitante acessa `/{code}`
- **Então:** recebe `404` (deletado vence expirado)

```mermaid
sequenceDiagram
    actor Visitante
    participant RH as RedirectHandler
    participant LS as LinkService
    participant LC as LinkCache (Redis)
    Visitante->>RH: GET /aB3dE9x
    RH->>LS: Resolve(ctx, "aB3dE9x")
    LS->>LC: Lookup(ctx, "aB3dE9x")
    LC-->>LS: link (deleted=true, expires_at no passado) + status active
    LS->>LS: Decide(now): regra 1 (deletado) avaliada antes da regra 2 (expirado)
    LS-->>RH: ErrLinkNotFound
    RH-->>Visitante: 404 link_not_found
```

### Cenário: link de dono revogado responde 404, mesmo se expirado
- **Dado:** um link expirado cujo dono teve a key revogada
- **Quando:** o visitante acessa `/{code}`
- **Então:** recebe `404` (revogado vence expirado)

```mermaid
sequenceDiagram
    actor Visitante
    participant RH as RedirectHandler
    participant LS as LinkService
    participant LC as LinkCache (Redis)
    Visitante->>RH: GET /aB3dE9x
    RH->>LS: Resolve(ctx, "aB3dE9x")
    LS->>LC: Lookup(ctx, "aB3dE9x")
    LC-->>LS: link (deleted=false, expires_at no passado) + user:{owner_id}:status = revoked
    LS->>LS: Decide(now): dono não ativo (regra 1) vence expirado (regra 2)
    LS-->>RH: ErrLinkNotFound
    RH-->>Visitante: 404 link_not_found
```

### Cenário: delete vale na hora em todas as instâncias
- **Dado:** um link ativo que já está no cache
- **E dado:** o dono acabou de deletar o link
- **Quando:** o visitante acessa `/{code}` em outra instância da API
- **Então:** recebe `404`

```mermaid
sequenceDiagram
    actor Dono
    participant A as API instância A
    actor Visitante
    participant B as API instância B
    participant R as Redis
    participant PG as Postgres
    Note over R: link:{code} já está no cache como ativo
    Dono->>A: delete do link (fluxo da story 7)
    A->>PG: UPDATE links SET deleted_at, deleted_by = owner, COMMIT
    A->>R: DEL link:{code}
    A-->>Dono: delete confirmado
    Visitante->>B: GET /aB3dE9x
    B->>R: Lookup link:{code} + user:{owner_id}:status
    R-->>B: miss em link:{code}
    B->>PG: GetForRedirect("aB3dE9x")
    PG-->>B: linha com deleted = true
    B->>R: Populate (SET link:{code} com d=true, TTL)
    B->>B: Decide(now): deletado
    B-->>Visitante: 404 link_not_found
```

### Cenário: expiração encurtada vale na hora
- **Dado:** um link ativo que já está no cache
- **E dado:** o dono mudou o `expires_at` para daqui a 2 minutos, e esse prazo já passou
- **Quando:** o visitante acessa `/{code}`
- **Então:** recebe `410`

```mermaid
sequenceDiagram
    actor Dono
    participant A as API instância A
    actor Visitante
    participant B as API instância B
    participant R as Redis
    participant PG as Postgres
    Note over R: link:{code} no cache com o expires_at antigo
    Dono->>A: update de expires_at para agora + 2 min (fluxo da story 6)
    A->>PG: UPDATE links SET expires_at, COMMIT
    A->>R: DEL link:{code}
    A-->>Dono: update confirmado
    Visitante->>B: GET /aB3dE9x (ainda dentro dos 2 min)
    B->>R: Lookup
    R-->>B: miss em link:{code}
    B->>PG: GetForRedirect("aB3dE9x")
    PG-->>B: linha com o novo expires_at
    B->>R: Populate (SET link:{code} com o novo expires_at)
    B-->>Visitante: 302
    Note over Visitante,PG: passam os 2 minutos, sem nova escrita
    Visitante->>B: GET /aB3dE9x
    B->>R: Lookup
    R-->>B: hit, expires_at novo + status active
    B->>B: Decide(now): now >= expires_at novo
    B-->>Visitante: 410 link_expired
```

### Cenário: Redis fora, redirect continua correto
- **Dado:** o Redis está indisponível
- **E dado:** existe um link ativo
- **Quando:** o visitante acessa `/{code}`
- **Então:** recebe `302` para o destino certo, com dados consultados no Postgres

```mermaid
sequenceDiagram
    actor Visitante
    participant MW as ClientIP + RateLimit
    participant RH as RedirectHandler
    participant LS as LinkService
    participant LC as LinkCache (Redis fora)
    participant LR as LinkRepository (Postgres)
    participant CC as ClickCounter
    Visitante->>MW: GET /aB3dE9x
    MW->>MW: script do token bucket falha, fail open (story 9)
    MW->>RH: segue a requisição
    RH->>LS: Resolve(ctx, "aB3dE9x")
    LS->>LC: Lookup(ctx com REDIS_OP_TIMEOUT, "aB3dE9x")
    LC-->>LS: erro (conexão recusada ou timeout)
    LS->>LS: métrica cache_lookups result=error, log amostrado
    LS->>LR: GetForRedirect(ctx, "aB3dE9x")
    LR-->>LS: linha ativa, owner_status active
    Note over LS,LC: Populate é pulado, porque o Redis falhou nesta requisição
    LS->>LS: Decide(now): ativo
    LS-->>RH: target original_url
    RH-->>Visitante: 302, Location = original_url
    RH->>CC: Record(code) sem bloquear
```

### Cenário: Postgres fora com link no cache
- **Dado:** o Postgres está indisponível
- **E dado:** o link ativo está no cache
- **Quando:** o visitante acessa `/{code}`
- **Então:** recebe `302` para o destino

```mermaid
sequenceDiagram
    actor Visitante
    participant RH as RedirectHandler
    participant LS as LinkService
    participant LC as LinkCache (Redis)
    participant LR as LinkRepository (Postgres fora)
    participant CC as ClickCounter
    Visitante->>RH: GET /aB3dE9x
    RH->>LS: Resolve(ctx, "aB3dE9x")
    LS->>LC: Lookup(ctx, "aB3dE9x")
    LC-->>LS: hit, link ativo + status do dono active
    LS->>LS: Decide(now): ativo
    LS-->>RH: target original_url
    RH-->>Visitante: 302, Location = original_url
    RH->>CC: Record(code) sem bloquear
    Note over LR: Postgres não é consultado neste caminho
```

### Cenário: Postgres fora com link fora do cache
- **Dado:** o Postgres está indisponível
- **E dado:** o link não está no cache
- **Quando:** o visitante acessa `/{code}`
- **Então:** recebe `503` (erro temporário), não `404`

```mermaid
sequenceDiagram
    actor Visitante
    participant RH as RedirectHandler
    participant LS as LinkService
    participant LC as LinkCache (Redis)
    participant LR as LinkRepository (Postgres fora)
    Visitante->>RH: GET /aB3dE9x
    RH->>LS: Resolve(ctx, "aB3dE9x")
    LS->>LC: Lookup(ctx, "aB3dE9x")
    LC-->>LS: miss em link:{code}
    LS->>LR: GetForRedirect(ctx com REDIRECT_DB_TIMEOUT, "aB3dE9x")
    LR-->>LS: erro de conexão ou deadline excedido (não é ErrNotFound)
    LS->>LS: métrica db_lookups result=error, log amostrado
    LS-->>RH: ErrUnavailable
    RH-->>Visitante: 503, Retry-After 1, JSON error.code = service_unavailable
```

### Cenário: meta de latência
- **Dado:** o ambiente local tem 2+ instâncias, o rate limit está ligado, o tráfego simula muitos IPs distintos e o cache tem uma mistura realista (cerca de 90% de hit)
- **Quando:** o load test envia 5.000 req/s de redirect
- **Então:** o p99 fica abaixo de 100ms, com menos de 0,1% de respostas com erro ou fora do esperado, e respostas `429` não contam como sucesso

```mermaid
sequenceDiagram
    actor Op as Operador
    participant K6 as k6 (rede loadtest)
    participant TR as Traefik
    participant API as API (api-1 e api-2)
    participant R as Redis
    participant PG as Postgres
    Op->>PG: loadtest/seed.sql (codes h, e, d, c determinísticos)
    Op->>R: FLUSHDB (cache e buckets zerados)
    Op->>K6: k6 run loadtest/redirect.js
    Note over K6: cenário warmup, 60 s, rampa até 5.000 req/s sobre o conjunto quente
    Note over K6: cenário steady, 5 min a 5.000 req/s, 9 de cada 10 iterações no conjunto quente e 1 num code frio inédito
    K6->>TR: GET /{code}, X-Forwarded-For = IP do pool 198.18.0.0/15, sem seguir redirect
    TR->>API: round robin, X-Forwarded-For = IP falso + IP do k6
    API->>API: ClientIP pula o IP do k6 (CIDR confiável só no override de load test)
    API->>R: token bucket rl:redirect:{ip}
    API->>R: Lookup link:{code} + user:{owner_id}:status
    R-->>API: hit (conjunto quente)
    API-->>TR: 302, 404 ou 410, conforme o prefixo do code
    TR-->>K6: resposta
    K6->>K6: check status esperado (429 e 5xx são falha)
    K6->>K6: thresholds no steady, p99 abaixo de 100 ms, checks acima de 0.999, dropped_iterations = 0
    Op->>API: lê /metrics (porta interna) antes e depois do steady
    API-->>Op: shortener_redirect_cache_lookups_total por result, hit ratio perto de 0.90
```

## Implementation Details

- Classes/modules:
  - `RedirectHandler` (camada handler, novo): handler de `GET /{code}` no router chi. Valida o formato do code, chama `LinkService.Resolve`, traduz o resultado em `302`/`404`/`410`/`503` e chama `ClickCounter.Record` só no `302`. Atende todos os ACs.
  - Montagem do router (camada `cmd/api`, novo): a rota `GET /{code}` passa pelos middlewares `ClientIP` e `RateLimit` de escopo redirect (story 9). `/metrics` e `/healthz` ficam num segundo `http.Server` em porta interna (`METRICS_ADDR`), fora do Traefik. Motivo: `metrics` e `healthz` têm 7 caracteres base62 e seriam um code válido, então o router público não pode ter nenhuma rota de 1 segmento além de `/{code}`. Atende AC1 e AC4.
  - `LinkService.Resolve` (camada service, método novo no `LinkService`): orquestra cache, Postgres e a regra de status. Atende todos os ACs.
  - `RedirectTarget` + `Decide(now)` (camada service, novo): função pura com a ordem de avaliação `404 > 410 > 302`. Atende AC1, AC2, AC3, AC5, AC6, AC7, AC9.
  - `Clock` (camada service, interface nova, `time.Now` em produção): permite testar o instante exato da expiração. Atende AC3.
  - `LinkCache` (camada cache, novo): `Lookup` e `Populate` das chaves `link:{code}` e `user:{id}:status`. Atende AC1, AC5, AC8, AC9, AC10, AC11, AC12.
  - `LinkRepository.GetForRedirect` (camada repository, novo): query sqlc `GetLinkForRedirect` + wrapper que mapeia `pgx.ErrNoRows` para `repository.ErrNotFound`. Atende AC4, AC5, AC10, AC12.
  - `RedirectMetrics` (camada handler/service, novo): contadores e histograma Prometheus do redirect. Atende AC13.
  - `loadtest/redirect.js`, `loadtest/seed.sql` e o override `docker-compose.loadtest.yml` (novos). Atende AC13.
  - `config` (modificado): `CACHE_LINK_TTL`, `REDIS_OP_TIMEOUT`, `REDIRECT_DB_TIMEOUT`, `METRICS_ADDR`.

- Interface:
  ```go
  // service
  var (
      ErrLinkNotFound = errors.New("link não encontrado")         // 404
      ErrLinkExpired  = errors.New("link expirado")               // 410
      ErrUnavailable  = errors.New("dados do link indisponíveis") // 503
  )

  type Clock interface{ Now() time.Time }

  type RedirectCache interface {
      Lookup(ctx context.Context, code string) (cache.LookupResult, error)
      Populate(ctx context.Context, code string, e cache.LinkEntry, ownerStatus string) error
  }

  type RedirectRepository interface {
      GetForRedirect(ctx context.Context, code string) (repository.RedirectRow, error)
  }

  func (s *LinkService) Resolve(ctx context.Context, code string) (targetURL string, err error)
  func (t RedirectTarget) Decide(now time.Time) error

  // handler
  type LinkResolver interface {
      Resolve(ctx context.Context, code string) (string, error)
  }
  type ClickRecorder interface{ Record(code string) } // story 4, não bloqueia

  func NewRedirectHandler(links LinkResolver, clicks ClickRecorder, m *RedirectMetrics) *RedirectHandler
  func (h *RedirectHandler) ServeHTTP(w http.ResponseWriter, r *http.Request)

  // cache
  type LinkEntry struct {
      OwnerID     string `json:"o"`
      OriginalURL string `json:"u"`
      ExpiresAtUS int64  `json:"e"` // unix em microssegundos, mesma precisão do timestamptz
      Deleted     bool   `json:"d"`
  }
  type LookupResult struct {
      Link        *LinkEntry // nil = miss
      OwnerStatus string     // "" = miss
  }
  func (c *LinkCache) Lookup(ctx context.Context, code string) (LookupResult, error)
  func (c *LinkCache) Populate(ctx context.Context, code string, e LinkEntry, ownerStatus string) error
  ```

- API contract:
  - `GET /{code}`, público, sem auth. `code` = `[0-9A-Za-z]{7}`.
  - `302 Found`: header `Location: <original_url>`, `Cache-Control: private, no-store`, corpo vazio. Não usar `http.Redirect`, que escreve um corpo HTML.
  - `404 Not Found`: `Content-Type: application/json; charset=utf-8`, corpo `{"error":{"code":"link_not_found","message":"link não encontrado"}}`. Vale para code com formato inválido, inexistente, deletado (dono ou admin) e dono revogado. A resposta é idêntica nos quatro casos, sem indicar o motivo.
  - `410 Gone`: `{"error":{"code":"link_expired","message":"link expirado"}}`.
  - `503 Service Unavailable`: header `Retry-After: 1`, `{"error":{"code":"service_unavailable","message":"serviço temporariamente indisponível, tente de novo"}}`.
  - `429 Too Many Requests`: produzido pelo middleware de rate limit (story 9), com `Retry-After`.
  - Todas as respostas de erro usam `Cache-Control: no-store`, para que um `404` ou `410` não fique guardado no navegador depois de um restore.
  - `HEAD /{code}` e outros métodos: `405` do chi (só `GET` conta clique).

- Code samples:
  ```go
  // handler: RedirectHandler
  func validCode(code string) bool {
      if len(code) != 7 {
          return false
      }
      for i := 0; i < len(code); i++ {
          c := code[i]
          if !(c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z') {
              return false
          }
      }
      return true
  }

  func (h *RedirectHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
      start := time.Now()
      code := chi.URLParam(r, "code")
      status := h.serve(w, r, code)
      h.metrics.Observe(status, time.Since(start))
  }

  func (h *RedirectHandler) serve(w http.ResponseWriter, r *http.Request, code string) int {
      if !validCode(code) {
          return writeError(w, http.StatusNotFound, "link_not_found", "link não encontrado")
      }
      target, err := h.links.Resolve(r.Context(), code)
      switch {
      case err == nil:
          w.Header().Set("Location", target)
          w.Header().Set("Cache-Control", "private, no-store")
          w.WriteHeader(http.StatusFound)
          h.clicks.Record(code) // só no 302 (story 4)
          return http.StatusFound
      case errors.Is(err, service.ErrLinkNotFound):
          return writeError(w, http.StatusNotFound, "link_not_found", "link não encontrado")
      case errors.Is(err, service.ErrLinkExpired):
          return writeError(w, http.StatusGone, "link_expired", "link expirado")
      default: // ErrUnavailable ou inesperado: nunca 404
          w.Header().Set("Retry-After", "1")
          return writeError(w, http.StatusServiceUnavailable, "service_unavailable",
              "serviço temporariamente indisponível, tente de novo")
      }
  }
  ```
  ```go
  // handler: helper de erro no formato do baseline (compartilhado com as outras rotas)
  func writeError(w http.ResponseWriter, status int, code, msg string) int {
      w.Header().Set("Content-Type", "application/json; charset=utf-8")
      w.Header().Set("Cache-Control", "no-store")
      w.WriteHeader(status)
      _ = json.NewEncoder(w).Encode(errorBody{Error: errorDetail{Code: code, Message: msg}})
      return status
  }
  ```
  ```go
  // cmd/api: montagem das rotas
  public := chi.NewRouter()
  public.Use(middleware.Recoverer)
  public.With(realIP.Middleware, rateLimit.Redirect).Get("/{code}", redirectHandler.ServeHTTP)
  // rotas da API do dono ficam em caminhos com mais de 1 segmento (ex.: /v1/...)

  ops := chi.NewRouter()
  ops.Handle("/metrics", promhttp.Handler())
  ops.Get("/healthz", liveness) // não verifica Redis nem Postgres

  go serve(cfg.MetricsAddr, ops) // porta interna, não publicada no Traefik
  serve(cfg.HTTPAddr, public)
  ```
  ```go
  // service: regra de status, pura
  type RedirectTarget struct {
      OwnerID     string
      OriginalURL string
      ExpiresAt   time.Time
      Deleted     bool
      OwnerStatus string
  }

  func (t RedirectTarget) Decide(now time.Time) error {
      if t.Deleted || t.OwnerStatus != OwnerActive { // regra 1; status desconhecido também vira 404
          return ErrLinkNotFound
      }
      if !now.Before(t.ExpiresAt) { // regra 2: agora >= expires_at
          return ErrLinkExpired
      }
      return nil // regra 3
  }
  ```
  ```go
  // service: LinkService.Resolve
  func (s *LinkService) Resolve(ctx context.Context, code string) (string, error) {
      res, cacheErr := s.cache.Lookup(ctx, code)
      switch {
      case cacheErr != nil:
          s.metrics.CacheLookup("error")
          s.logCacheErr(cacheErr) // amostrado, no máximo 1 por segundo
      case res.Link != nil && res.OwnerStatus != "":
          s.metrics.CacheLookup("hit")
          return decideTarget(targetFromCache(*res.Link, res.OwnerStatus), s.clock.Now())
      default:
          s.metrics.CacheLookup("miss")
      }

      dbCtx, cancel := context.WithTimeout(ctx, s.cfg.RedirectDBTimeout)
      defer cancel()
      row, err := s.repo.GetForRedirect(dbCtx, code)
      if errors.Is(err, repository.ErrNotFound) {
          s.metrics.DBLookup("not_found")
          return "", ErrLinkNotFound // não grava no cache
      }
      if err != nil {
          s.metrics.DBLookup(dbErrLabel(ctx, err)) // "canceled" se o visitante desistiu, senão "error"
          return "", fmt.Errorf("%w: %v", ErrUnavailable, err)
      }
      s.metrics.DBLookup("found")

      t := targetFromRow(row)
      if cacheErr == nil { // Redis respondeu nesta requisição
          if err := s.cache.Populate(ctx, code, entryFrom(t), t.OwnerStatus); err != nil {
              s.logCacheErr(err) // falha de populate não muda a resposta
          }
      }
      return decideTarget(t, s.clock.Now())
  }

  func decideTarget(t RedirectTarget, now time.Time) (string, error) {
      if err := t.Decide(now); err != nil {
          return "", err
      }
      return t.OriginalURL, nil
  }
  ```
  ```go
  // cache: LinkCache.Populate
  func (c *LinkCache) Populate(ctx context.Context, code string, e LinkEntry, ownerStatus string) error {
      ctx, cancel := context.WithTimeout(ctx, c.opTimeout)
      defer cancel()
      b, err := json.Marshal(e)
      if err != nil {
          return err
      }
      _, err = c.rdb.Pipelined(ctx, func(p redis.Pipeliner) error {
          p.Set(ctx, "link:"+code, b, c.linkTTL)
          // NX: nunca sobrescreve um status gravado por revoke/reemissão (story 1)
          p.SetNX(ctx, "user:"+e.OwnerID+":status", ownerStatus, c.linkTTL)
          return nil
      })
      return err
  }
  ```
  ```go
  // cache: LinkCache.Lookup via script Lua (decidido: uma ida ao Redis; Redis single, não Cluster)
  var lookupScript = redis.NewScript(`
  local link = redis.call('GET', KEYS[1])
  if not link then return {false, false} end
  local owner = cjson.decode(link)['o']
  return {link, redis.call('GET', 'user:' .. owner .. ':status')}
  `)

  func (c *LinkCache) Lookup(ctx context.Context, code string) (LookupResult, error) {
      ctx, cancel := context.WithTimeout(ctx, c.opTimeout)
      defer cancel()
      vals, err := lookupScript.Run(ctx, c.rdb, []string{"link:" + code}).Slice() // EVALSHA, cai para EVAL
      if err != nil {
          return LookupResult{}, err
      }
      return decodeLookup(vals) // nil -> miss; JSON inválido -> trata como miss e loga
  }
  // Opção B: GET link:{code}; se hit, GET user:{owner_id}:status. Mesma assinatura, 2 idas ao Redis no hit.
  ```
  ```sql
  -- repository: query sqlc
  -- name: GetLinkForRedirect :one
  SELECT l.code,
         l.owner_id,
         l.original_url,
         l.expires_at,
         (l.deleted_at IS NOT NULL)::boolean AS deleted,
         u.status AS owner_status
  FROM links l
  JOIN users u ON u.id = l.owner_id
  WHERE l.code = $1;
  ```
  ```go
  // repository: wrapper
  func (r *LinkRepository) GetForRedirect(ctx context.Context, code string) (RedirectRow, error) {
      row, err := r.q.GetLinkForRedirect(ctx, code)
      if errors.Is(err, pgx.ErrNoRows) {
          return RedirectRow{}, ErrNotFound
      }
      return RedirectRow(row), err
  }
  ```
  ```js
  // loadtest/redirect.js (k6)
  import http from 'k6/http';
  import { check } from 'k6';
  import exec from 'k6/execution';

  const BASE = __ENV.BASE_URL || 'http://traefik';
  const HOT = 10000, EXPIRED = 100, DELETED = 100, IP_POOL = 20000;
  const pad = (n) => String(n).padStart(6, '0');
  const ip = (i) => `198.18.${(i >> 8) & 255}.${i & 255}`; // RFC 2544, fora dos CIDRs confiáveis

  export const options = {
    discardResponseBodies: true,
    scenarios: {
      warmup: { executor: 'ramping-arrival-rate', startRate: 500, timeUnit: '1s',
                stages: [{ target: 5000, duration: '60s' }],
                preAllocatedVUs: 500, maxVUs: 3000, exec: 'hot' },
      steady: { executor: 'constant-arrival-rate', rate: 5000, timeUnit: '1s', duration: '5m',
                startTime: '60s', preAllocatedVUs: 1000, maxVUs: 3000, exec: 'mixed' },
    },
    thresholds: {
      'http_req_duration{scenario:steady}': ['p(99)<100'],
      'checks{scenario:steady}': ['rate>0.999'],
      'dropped_iterations{scenario:steady}': ['count==0'], // garante que os 5.000 req/s saíram
    },
  };

  function pickHot() {
    const r = Math.random();
    if (r < 0.01) return ['e' + pad(Math.floor(Math.random() * EXPIRED)), 410];
    if (r < 0.02) return ['d' + pad(Math.floor(Math.random() * DELETED)), 404];
    return ['h' + pad(Math.floor(Math.random() * HOT)), 302];
  }

  function hit(code, want) {
    const res = http.get(`${BASE}/${code}`, {
      redirects: 0,
      headers: { 'X-Forwarded-For': ip(Math.floor(Math.random() * IP_POOL)) },
    });
    check(res, { 'status esperado': (r) => r.status === want }); // 429 e 5xx falham aqui
  }

  export function hot() { const [c, w] = pickHot(); hit(c, w); }

  export function mixed() {
    const i = exec.scenario.iterationInTest;
    if (i % 10 === 0) hit('c' + pad(i / 10), 302); // code frio inédito: miss garantido
    else { const [c, w] = pickHot(); hit(c, w); }
  }
  ```
  ```yaml
  # docker-compose.loadtest.yml (override só para o load test)
  networks:
    loadtest:
      ipam: { config: [{ subnet: 172.30.0.0/24 }] }
  services:
    traefik:
      networks: [default, loadtest]
      command:
        - --entrypoints.web.forwardedHeaders.trustedIPs=172.30.0.0/24
    api:
      environment:
        TRUSTED_PROXY_CIDRS: "${PROXY_CIDR},172.30.0.0/24"
    k6:
      image: grafana/k6
      networks: [loadtest]
      volumes: ["./loadtest:/scripts"]
      command: run --summary-export /scripts/results/summary.json /scripts/redirect.js
  ```

- Data/schema:
  - Sem tabela nova e sem migration nesta story. Lê `links` (story 2: `code` com índice único, `owner_id`, `original_url`, `expires_at`, `deleted_at`) e o status do dono em `users` (story 1).
  - A query usa `users.status` com valores `active` | `revoked` (definido na story 1), os mesmos da chave `user:{id}:status`.
  - Redis:
    - `link:{code}` = JSON compacto de `LinkEntry` (`o`, `u`, `e`, `d`), com TTL `CACHE_LINK_TTL` (padrão 1h). Links deletados também entram no cache (`d=true`), para que o `404` continue certo com o Postgres fora. Codes inexistentes não entram no cache.
    - `expires_at` vai em microssegundos (`UnixMicro`), igual ao `timestamptz`, para que o cache e o Postgres deem o mesmo resultado no instante exato (AC3).
    - O status calculado não é guardado no cache. Ele é calculado a cada requisição a partir de `expires_at` e do relógio da instância, então a expiração natural vale na hora sem depender de TTL (AC9).
    - `user:{id}:status` populado pelo redirect com `SET NX` e TTL `CACHE_LINK_TTL`. Revoke e reemissão (story 1) gravam com `SET` incondicional e vencem sempre.
  - Seed do load test (`loadtest/seed.sql`, via `generate_series`): 1.000 usuários ativos; codes determinísticos de 7 caracteres base62: `h000000..h009999` ativos (conjunto quente), `e000000..e000099` expirados, `d000000..d000099` deletados, `c000000..c199999` ativos (conjunto frio, 150.000 usados em 5 min a 500 req/s). `expires_at = now() + 7 dias` para os ativos.
  - Novas variáveis de ambiente: `CACHE_LINK_TTL` (1h), `REDIS_OP_TIMEOUT` (50ms, por comando do redirect), `REDIRECT_DB_TIMEOUT` (300ms), `METRICS_ADDR` (`:9090`).

- Error handling:
  - Formato de code inválido: `404` direto, sem ir ao Redis nem ao Postgres.
  - Redis com erro ou timeout no `Lookup`: segue para o Postgres. O `Populate` é pulado nessa requisição, para não pagar um segundo timeout (AC10).
  - Falha no `Populate`: só log e métrica, a resposta não muda.
  - JSON inválido em `link:{code}`: tratado como miss e logado. O `Populate` seguinte corrige a chave.
  - Link no cache mas `user:{id}:status` ausente: vai ao Postgres. Se o Postgres estiver fora, responde `503`, porque não dá para saber se o dono foi revogado.
  - Postgres sem linha (`repository.ErrNotFound`): `404`.
  - Qualquer outro erro do Postgres (conexão recusada, pool esgotado, deadline de `REDIRECT_DB_TIMEOUT`): `ErrUnavailable` vira `503` com `Retry-After: 1`, nunca `404` (AC12).
  - Redis e Postgres fora ao mesmo tempo: `503`.
  - Visitante cancela a requisição (`context.Canceled`): o handler tenta escrever `503`, mas a métrica usa o rótulo `canceled`, para não parecer falha do Postgres.
  - Status de dono desconhecido (nem `active` nem `revoked`): `404`, falha fechada.

- Dependencies/integration points:
  - Story 1: coluna de status em `users`. Revoke e reemissão gravam `user:{id}:status` com `SET` incondicional, depois do commit.
  - Story 2: schema de `links`, codes base62 de 7 caracteres, `original_url` já validada (http/https).
  - Story 4: `ClickCounter.Record(code)`, sem bloquear (envio não bloqueante ao channel, descarta se estiver cheio).
  - Stories 6, 7 e 8: `DEL link:{code}` depois do commit em update de `expires_at`, delete e restore.
  - Story 9: middlewares `ClientIP` (CIDRs confiáveis via `TRUSTED_PROXY_CIDRS`, leitura do `X-Forwarded-For` da direita para a esquerda pulando proxies confiáveis) e `RateLimit` de escopo redirect, com fail open.

- Non-functional requirements:
  - Latência (AC13): no hit, o redirect faz 2 idas ao Redis (token bucket + `Lookup` via Lua) e nenhuma ao Postgres. No miss, faz 1 query por PK/índice único + 1 pipeline de `Populate`. Sem alocação pesada: JSON pequeno, `validCode` sem regex.
  - Pools: `pgxpool` com `DB_MAX_CONNS` (padrão 20 por instância) e `go-redis` com o `PoolSize` padrão. Timeouts curtos (`REDIS_OP_TIMEOUT`, `REDIRECT_DB_TIMEOUT`) para que um Redis ou Postgres lento vire fallback ou `503`, não fila.
  - `http.Server` com `ReadHeaderTimeout` e `IdleTimeout` definidos. Traefik usa keep-alive com as instâncias.
  - Concorrência: a regra de status é uma função pura sobre um snapshot lido de uma vez (`Lookup` ou uma query só), então nada é lido pela metade.
  - Corrida do cache-aside (decidido): se um redirect lê o Postgres antes do commit de uma escrita e grava `link:{code}` depois do `DEL`, o cache ficaria com o estado antigo até o `CACHE_LINK_TTL`. Para fechar essa janela, todo fluxo de escrita (stories 6, 7 e 8) chama `LinkCache.Invalidate`, que faz `DEL link:{code}` logo depois do commit e um segundo `DEL` cerca de 1s depois (`CACHE_INVALIDATE_SECOND_DEL_DELAY`, padrão 1s, maior que `REDIRECT_DB_TIMEOUT` + `REDIS_OP_TIMEOUT`). Para `user:{id}:status`, o `SET NX` já fecha a corrida.
  - Load test (AC13), decisões que resolvem o tag 🔧:
    - Ferramenta: k6 num container da rede `loadtest`, contra o Traefik, com `redirects: 0` (não segue para o destino).
    - Perfil: aquecimento de 60 s (rampa de 500 a 5.000 req/s, só no conjunto quente), depois 5 min a 5.000 req/s constantes. Só o cenário `steady` entra nos thresholds.
    - Mistura: 9 de cada 10 requisições vão ao conjunto quente, já no cache (98% ativos `302`, 1% expirados `410`, 1% deletados `404`). 1 de cada 10 vai a um code frio inédito, então o miss é garantido e o hit fica em cerca de 90%. O hit ratio é conferido pelo `shortener_redirect_cache_lookups_total` antes e depois do steady.
    - IPs distintos: o k6 envia `X-Forwarded-For` com um IP aleatório de um pool de 20.000 em `198.18.0.0/15` (faixa de benchmark, fora de qualquer CIDR confiável). Só no override de load test, o Traefik confia no `X-Forwarded-For` vindo da rede do k6 e a API inclui a sub-rede do k6 em `TRUSTED_PROXY_CIDRS`. Assim o `ClientIP` pula o IP do k6 e pega o IP falso. O pool é grande o bastante para a taxa média por IP (cerca de 0,25 req/s) ficar abaixo da recarga padrão do escopo redirect, com o rate limit ligado de verdade.
    - Sucesso: `p(99) < 100ms`, `checks > 0.999` (status diferente do esperado, `429` e `5xx` contam como falha), `dropped_iterations == 0`. Antes de cada rodada: seed aplicado e `FLUSHDB` no Redis. O README registra o hardware e o `summary.json`.

- Observability:
  - Métricas (sem labels de alta cardinalidade, nunca `code` nem IP):
    - `shortener_redirect_requests_total{status="302|404|410|503"}`.
    - `shortener_redirect_duration_seconds` (histograma, buckets de 1ms a 250ms).
    - `shortener_redirect_cache_lookups_total{result="hit|miss|error"}`: mede o hit ratio do AC13 e mostra o modo Redis fora.
    - `shortener_redirect_db_lookups_total{result="found|not_found|error|canceled"}`: mostra o modo Postgres fora.
  - Logs `slog` JSON: erros de Redis e Postgres no nível `warn`, com amostragem (no máximo 1 por segundo por tipo de erro), para não inundar a saída a 5.000 req/s durante uma queda. Campos: `code`, `source` (`cache` | `db`), `error`. Nunca logar `original_url`.
  - Alertas sugeridos (regras Prometheus documentadas no README): `rate(shortener_redirect_cache_lookups_total{result="error"}[1m]) > 0` (redirect em fallback para o Postgres) e `rate(shortener_redirect_requests_total{status="503"}[1m]) > 0`.
  - `/healthz` é só liveness e não verifica Redis nem Postgres. Se verificasse, o Traefik tiraria todas as instâncias do ar numa queda e os modos degradados dos AC10 a AC12 nunca rodariam.

- Security/permissions:
  - Rota pública, sem auth. A única proteção é o rate limit por IP (story 9).
  - Deletado, revogado, inexistente e formato inválido respondem com o mesmo `404` e o mesmo corpo, sem dizer se o code já existiu ou se o dono foi revogado.
  - `Location` recebe só a `original_url` validada na criação (story 2). O `net/http` também troca quebras de linha em valores de header, o que evita injeção de header.
  - `/metrics` e `/healthz` ficam na porta interna, sem publicação no Traefik.
  - No modo normal, o `X-Forwarded-For` só é aceito vindo do Traefik. A confiança na rede do k6 existe só no override de load test.
