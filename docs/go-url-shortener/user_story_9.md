# User Story 9

- **Summary:** O serviço limita o abuso em todas as instâncias sem cair junto com o Redis

## Use Case

- **As a** operador (admin)
- **I want to** que o sistema limite a criação de links por API key, o redirect por IP e as tentativas de key inválida por IP
- **so that** um abusador não consiga inundar o serviço nem descobrir keys por força bruta, e os visitantes legítimos continuem sendo atendidos

## Regras (PRD §5 Rate limit)

- O algoritmo é token bucket. A capacidade e a taxa de recarga são configuráveis por env, separadas por escopo.
- Escopos:
  - criação de links por API key: toda tentativa conta, inclusive as rejeitadas pela validação;
  - redirect por IP do visitante;
  - API key inválida ou ausente, por IP.
- Os outros endpoints do dono não têm limite.
- O limite é distribuído: a soma das requisições vale para todas as instâncias.
- Uma requisição acima do limite recebe um erro de limite excedido, com a indicação de quando tentar de novo.
- Com o Redis fora, as requisições passam (fail open). Quando o Redis volta, o limite volta a valer.

## Story Flow

Feature nova: não existe rate limit hoje, então há um único diagrama (sem AS IS/TO BE). Os handlers de redirect (Story 3) e de criação (Story 2) aparecem como caixas-pretas.

```mermaid
flowchart TD
    Req(["Requisição HTTP do cliente"]) --> Traefik["Traefik: descarta X-Forwarded-For do cliente e grava o IP de origem"]
    Traefik --> ClientIP["Middleware ClientIP"]
    ClientIP --> Trusted{"RemoteAddr está em TRUSTED_PROXY_CIDRS?"}
    Trusted -->|"sim"| XFF["IP = primeiro IP não confiável do X-Forwarded-For, lido da direita para a esquerda"]
    Trusted -->|"não"| Remote["IP = RemoteAddr"]
    XFF --> Route{"Qual rota?"}
    Remote --> Route

    Route -->|"GET /{code}"| RLRedirect["RateLimit: Take em rl:redirect:{ip}"]
    Route -->|"rotas /links"| Peek["Authenticate: Peek em rl:authfail:{ip}"]
    Route -->|"/metrics e /healthz"| Free["Sem rate limit"]

    RLRedirect --> RedirOK{"Tem token?"}
    RedirOK -->|"não"| R429A["429 + Retry-After, clique não conta"]
    RedirOK -->|"sim ou fail open"| Redirect["RedirectHandler (Story 3)"]

    Peek --> PeekOK{"Balde authfail tem token?"}
    PeekOK -->|"não"| R429B["429 + Retry-After, key nem é testada"]
    PeekOK -->|"sim ou fail open"| Validate{"Key válida?"}
    Validate -->|"inválida ou ausente"| TakeFail["Take em rl:authfail:{ip}"]
    TakeFail --> TakeFailOK{"Tem token?"}
    TakeFailOK -->|"não"| R429C["429 + Retry-After"]
    TakeFailOK -->|"sim ou fail open"| R401["401 unauthorized"]
    Validate -->|"válida"| OwnerRoute{"É POST /links?"}
    OwnerRoute -->|"sim"| RLCreate["RateLimit: Take em rl:create:{user_id}"]
    OwnerRoute -->|"não: listar, ver, atualizar, deletar, restaurar"| OwnerHandlers["Handlers do dono, sem limite"]
    RLCreate --> CreateOK{"Tem token?"}
    CreateOK -->|"não"| R429D["429 + Retry-After"]
    CreateOK -->|"sim ou fail open"| Create["CreateHandler: valida e cria (Story 2)"]

    subgraph Limiter["RateLimiter.Take / Peek (compartilhado por todos os escopos)"]
        Lua["EVALSHA token_bucket.lua: atômico, relógio = TIME do Redis"] --> RedisOK{"Redis respondeu dentro do timeout?"}
        RedisOK -->|"sim"| Decision["Decision: allowed e retry_after"]
        RedisOK -->|"não"| FailOpen["Fail open: allowed = true, métrica fail_open, log só na transição"]
    end

    classDef edge fill:#87CEEB,stroke:#333,stroke-width:2px,color:darkblue
    classDef check fill:#FFD700,stroke:#333,stroke-width:2px,color:black
    classDef ok fill:#90EE90,stroke:#333,stroke-width:2px,color:darkgreen
    classDef err fill:#FFB6C1,stroke:#DC143C,stroke-width:2px,color:black

    class Req,Traefik,ClientIP,XFF,Remote,RLRedirect,Peek,TakeFail,RLCreate,Lua edge
    class Trusted,Route,RedirOK,PeekOK,Validate,TakeFailOK,OwnerRoute,CreateOK,RedisOK check
    class Free,Redirect,OwnerHandlers,Create,Decision,FailOpen ok
    class R429A,R429B,R429C,R429D,R401 err
```

## Acceptance Criteria

### Cenário: criação acima do limite por key
- **Dado:** o limite de criação é de 5 por minuto, com o balde cheio
- **Quando:** o dono faz a 6ª tentativa de criação em sequência
- **Então:** recebe o erro de limite excedido, com a indicação de quando tentar de novo

```mermaid
sequenceDiagram
    autonumber
    actor Dono
    participant T as Traefik
    participant MW as ClientIP + Authenticate
    participant RLM as RateLimit(create)
    participant L as RateLimiter
    participant R as Redis
    participant H as CreateHandler

    Note over R: rl:create:{user_id} com 0 tokens depois de 5 tentativas (capacidade 5, recarga 5/min)
    Dono->>T: POST /links (6ª tentativa) com Authorization Bearer key
    T->>MW: encaminha com X-Forwarded-For
    MW->>L: Peek(authfail, ip)
    L-->>MW: allowed=true
    MW->>MW: key válida, User no contexto
    MW->>RLM: next
    RLM->>L: Take(create, user_id)
    L->>R: EVALSHA token_bucket rl:create:{user_id} cap=5 rate=0.0833/s cost=1
    R-->>L: allowed=0, retry_ms=12000
    L-->>RLM: Decision allowed=false, RetryAfter=12s
    RLM-->>Dono: 429, Retry-After 12, error.code rate_limited
    Note over H: CreateHandler não é chamado
```

### Cenário: tentativas rejeitadas também gastam cota
- **Dado:** o limite de criação é de 5 por minuto, com o balde cheio
- **E dado:** o dono fez 5 tentativas com URL inválida
- **Quando:** o dono tenta criar um link válido
- **Então:** recebe o erro de limite excedido

```mermaid
sequenceDiagram
    autonumber
    actor Dono
    participant MW as ClientIP + Authenticate
    participant RLM as RateLimit(create)
    participant L as RateLimiter
    participant R as Redis
    participant H as CreateHandler

    Note over R: tentativas 1 a 4 com URL inválida já consumiram 4 tokens (resta 1)
    Dono->>MW: POST /links com url ftp://x (5ª tentativa, inválida)
    MW->>RLM: key válida, next
    RLM->>L: Take(create, user_id)
    L->>R: EVALSHA rl:create:{user_id} cost=1
    R-->>L: allowed=1 (tokens agora 0)
    L-->>RLM: allowed=true
    RLM->>H: next
    H->>H: valida o corpo, esquema não permitido
    H-->>Dono: 400 invalid_url (o token já foi gasto)
    Dono->>MW: POST /links com url https://exemplo.com (6ª tentativa, válida)
    MW->>RLM: key válida, next
    RLM->>L: Take(create, user_id)
    L->>R: EVALSHA rl:create:{user_id} cost=1
    R-->>L: allowed=0, retry_ms≈12000
    L-->>RLM: allowed=false
    RLM-->>Dono: 429 rate_limited com Retry-After
```

### Cenário: redirect acima do limite por IP
- **Dado:** o limite de redirect por IP está configurado
- **E dado:** um IP já usou toda a cota
- **Quando:** esse IP acessa um link ativo
- **Então:** recebe o erro de limite excedido, e o clique não conta

```mermaid
sequenceDiagram
    autonumber
    actor V as Visitante 203.0.113.7
    participant T as Traefik
    participant CIP as ClientIP
    participant RLM as RateLimit(redirect)
    participant L as RateLimiter
    participant R as Redis
    participant H as RedirectHandler
    participant CC as ClickCounter

    Note over R: rl:redirect:203.0.113.7 com 0 tokens
    V->>T: GET /{code}
    T->>CIP: X-Forwarded-For 203.0.113.7, RemoteAddr = IP do Traefik
    CIP->>CIP: RemoteAddr é confiável, ip = 203.0.113.7
    CIP->>RLM: next com ip no contexto
    RLM->>L: Take(redirect, 203.0.113.7)
    L->>R: EVALSHA rl:redirect:203.0.113.7 cost=1
    R-->>L: allowed=0, retry_ms=100
    L-->>RLM: allowed=false, RetryAfter=100ms
    RLM-->>V: 429 rate_limited, Retry-After 1
    Note over H,CC: RedirectHandler não roda, nada vai para o ClickCounter, o clique não conta
```

### Cenário: outro IP não é afetado
- **Dado:** o IP A está bloqueado no redirect
- **Quando:** o IP B acessa o mesmo link
- **Então:** o IP B recebe `302`

```mermaid
sequenceDiagram
    autonumber
    actor B as Visitante IP B
    participant T as Traefik
    participant CIP as ClientIP
    participant RLM as RateLimit(redirect)
    participant L as RateLimiter
    participant R as Redis
    participant H as RedirectHandler
    participant CC as ClickCounter

    Note over R: rl:redirect:{ip A} vazio, rl:redirect:{ip B} cheio ou inexistente
    B->>T: GET /{code}
    T->>CIP: X-Forwarded-For ip B
    CIP->>RLM: next com ip B no contexto
    RLM->>L: Take(redirect, ip B)
    L->>R: EVALSHA rl:redirect:{ip B} cost=1
    R-->>L: allowed=1
    L-->>RLM: allowed=true
    RLM->>H: next
    H->>H: resolve o link pelo cache ou Postgres (Story 3), link ativo
    H->>CC: enfileira o clique (Story 4)
    H-->>B: 302 Location original_url
```

### Cenário: brute-force de key
- **Dado:** o limite de tentativas com key inválida por IP está configurado
- **Quando:** um IP passa do limite de tentativas com key inválida ou sem key
- **Então:** esse IP recebe o erro de limite excedido

```mermaid
sequenceDiagram
    autonumber
    actor A as Cliente 198.51.100.9
    participant T as Traefik
    participant AUTH as Authenticate
    participant L as RateLimiter
    participant R as Redis
    participant US as UserService

    Note over R: rl:authfail:198.51.100.9 com 0 tokens (cada falha anterior consumiu 1 token e recebeu 401)
    A->>T: GET /links com Authorization Bearer chute-de-key
    T->>AUTH: encaminha, ip = 198.51.100.9
    AUTH->>L: Peek(authfail, 198.51.100.9)
    L->>R: EVALSHA rl:authfail:198.51.100.9 cost=0
    R-->>L: allowed=0, retry_ms=12000
    L-->>AUTH: allowed=false, RetryAfter=12s
    AUTH-->>A: 429 rate_limited, Retry-After 12
    Note over US: a key não é testada, então a resposta não revela se o chute era válido
```

### Cenário: limite somado entre instâncias
- **Dado:** 2+ instâncias atrás do proxy e um limite de 5 por minuto para uma key
- **Quando:** a key faz 6 tentativas de criação, distribuídas entre as instâncias
- **Então:** a 6ª tentativa recebe o erro de limite excedido

```mermaid
sequenceDiagram
    autonumber
    actor Dono
    participant T as Traefik
    participant A1 as API instância 1
    participant A2 as API instância 2
    participant R as Redis

    Note over R: rl:create:{user_id} é uma chave só, compartilhada. Tentativas 1 a 4 (alternadas entre A1 e A2) deixaram 1 token
    Dono->>T: POST /links (5ª tentativa)
    T->>A1: round robin
    A1->>R: EVALSHA rl:create:{user_id} cost=1
    R-->>A1: allowed=1 (tokens agora 0)
    A1-->>Dono: 201 ou 400, conforme a validação
    Dono->>T: POST /links (6ª tentativa)
    T->>A2: round robin
    A2->>R: EVALSHA rl:create:{user_id} cost=1
    R-->>A2: allowed=0, retry_ms≈12000
    A2-->>Dono: 429 rate_limited com Retry-After
```

### Cenário: pico permitido pelo balde
- **Dado:** um IP ficou parado tempo bastante para encher o balde
- **Quando:** o IP manda, de uma vez, um número de requisições igual à capacidade configurada
- **Então:** todas passam

```mermaid
sequenceDiagram
    autonumber
    actor V as Visitante
    participant API as API (ClientIP + RateLimit(redirect))
    participant R as Redis
    participant H as RedirectHandler

    Note over R: rl:redirect:{ip} expirou (PEXPIRE = capacidade / recarga) ou está cheio, capacidade = 100
    V->>API: requisição 1 de 100, todas enviadas juntas
    API->>R: EVALSHA rl:redirect:{ip} cost=1
    R-->>API: allowed=1 (balde inicia cheio, tokens agora 99)
    API->>H: next
    H-->>V: 302
    Note over API,R: requisições 2 a 99 seguem o mesmo caminho. O Redis executa um script por vez, sem perder nem duplicar consumo
    V->>API: requisição 100 de 100
    API->>R: EVALSHA rl:redirect:{ip} cost=1
    R-->>API: allowed=1 (tokens agora 0)
    API->>H: next
    H-->>V: 302
```

### Cenário: fail open com Redis fora
- **Dado:** o Redis está indisponível
- **Quando:** qualquer cliente manda requisições acima do limite configurado
- **Então:** nenhuma requisição recebe o erro de limite excedido

```mermaid
sequenceDiagram
    autonumber
    actor C as Cliente
    participant RLM as RateLimit middleware
    participant L as RateLimiter
    participant R as Redis
    participant M as Prometheus metrics + slog
    participant H as Handler da rota

    C->>RLM: requisição acima do limite (qualquer escopo)
    RLM->>L: Take(scope, id)
    L->>R: EVALSHA com timeout RATE_LIMIT_REDIS_TIMEOUT
    R--xL: conexão recusada ou timeout
    L->>M: decisions_total result=fail_open +1
    L->>M: na primeira falha apenas, fail_open gauge = 1 e log WARN
    L-->>RLM: allowed=true
    RLM->>H: next
    H-->>C: resposta normal da rota, nunca 429
```

### Cenário: limite volta quando o Redis volta
- **Dado:** o Redis estava indisponível e voltou
- **Quando:** um cliente passa do limite configurado
- **Então:** recebe o erro de limite excedido

```mermaid
sequenceDiagram
    autonumber
    actor C as Cliente
    participant RLM as RateLimit middleware
    participant L as RateLimiter
    participant R as Redis
    participant M as Prometheus metrics + slog

    Note over L: estado degraded = true desde a queda
    Note over R: Redis de volta, o balde do cliente já foi esvaziado pelas requisições após a volta
    C->>RLM: requisição acima do limite
    RLM->>L: Take(scope, id)
    L->>R: EVALSHA (go-redis cai para EVAL se o Redis reiniciou e perdeu o script)
    R-->>L: allowed=0, retry_ms
    L->>M: transição degraded para ok, fail_open gauge = 0 e log INFO
    L->>M: decisions_total result=limited +1
    L-->>RLM: allowed=false, RetryAfter
    RLM-->>C: 429 rate_limited com Retry-After
```

### Cenário: outros endpoints do dono sem limite
- **Dado:** o dono usou toda a cota de criação
- **Quando:** o dono lista, consulta, atualiza, deleta ou restaura links
- **Então:** as requisições não recebem o erro de limite excedido

```mermaid
sequenceDiagram
    autonumber
    actor Dono
    participant AUTH as Authenticate
    participant L as RateLimiter
    participant R as Redis
    participant H as ListLinksHandler

    Note over R: rl:create:{user_id} com 0 tokens. Esta rota não tem o middleware RateLimit(create)
    Dono->>AUTH: GET /links com key válida
    AUTH->>L: Peek(authfail, ip)
    L->>R: EVALSHA rl:authfail:{ip} cost=0
    R-->>L: allowed=1
    L-->>AUTH: allowed=true
    AUTH->>AUTH: key válida, User no contexto
    AUTH->>H: next
    H-->>Dono: 200 com a lista
    Note over AUTH,H: consultar, atualizar, deletar e restaurar seguem o mesmo caminho, sem consultar rl:create
```

## Implementation Details

Decisões que fecham os itens que estavam em 🔧 nesta story:

- **IP real atrás do proxy:** middleware próprio `ClientIP`. Ele só lê `X-Forwarded-For` quando `RemoteAddr` está em `TRUSTED_PROXY_CIDRS`. Lê o header da direita para a esquerda e usa o primeiro IP que não é de proxy confiável. Fora disso, usa `RemoteAddr`. IPv6 é agrupado por prefixo `/64`. O `middleware.RealIP` do chi **não** é usado, porque ele confia em `X-Forwarded-For`/`X-Real-IP` de qualquer origem e permitiria burlar o limite por IP.
- **Registro e alerta do fail open:** contador `shortener_ratelimit_decisions_total{result="fail_open"}`, gauge `shortener_ratelimit_fail_open` (0/1 por instância), log `WARN` só na transição ok→degradado e `INFO` na volta (sem log por requisição, para não inundar a 5.000 req/s), e regra de alerta Prometheus `ShortenerRateLimitFailOpen`.
- **Valores padrão por escopo** (todos sobrescrevíveis por env):

  | Escopo | Chave Redis | `CAPACITY` (pico) | `REFILL_PER_MIN` (taxa média) | TTL da chave |
  |---|---|---|---|---|
  | `create` | `rl:create:{user_id}` | 20 | 20 (1 a cada 3 s) | 60 s |
  | `redirect` | `rl:redirect:{ip}` | 100 | 600 (10/s) | 10 s |
  | `authfail` | `rl:authfail:{ip}` | 10 | 5 (1 a cada 12 s) | 120 s |

  O redirect é generoso de propósito (risco de NAT, PRD §9). O authfail é apertado: um cliente legítimo raramente erra a key mais de algumas vezes.

Plano:

- Classes/modules:
  - `config.Config` (modificado): ganha `RateLimit RateLimitConfig` e `TrustedProxies []netip.Prefix`, lidos de env e validados no boot. Serve AC1, AC3, AC5, AC7.
  - `service.RateLimiter` (novo): token bucket distribuído. `Take` consome 1 token. `Peek` só verifica se há token, sem consumir. Roda um script Lua embutido (`token_bucket.lua`) via `redis.Script` (EVALSHA, com fallback para EVAL). Faz o fail open, as métricas e o log de transição. Serve todos os ACs.
  - `handler.ClientIP` (novo middleware): resolve o IP real e o guarda no contexto. Serve AC3, AC4, AC5, AC7.
  - `handler.RateLimit` (novo middleware genérico): recebe um escopo e uma `KeyFunc` (`KeyByClientIP` ou `KeyByUserID`), chama `Take` e responde `429` quando não há token. Aplicado só em `GET /{code}` (redirect) e `POST /links` (create). Serve AC1, AC2, AC3, AC4, AC6, AC7, AC10.
  - `handler.Authenticate` (modificado; o middleware de auth da API do dono vem das stories do dono): ganha uma dependência `Limiter`. Faz `Peek(authfail, ip)` **antes** de testar a key e `Take(authfail, ip)` quando a key é inválida ou ausente. Serve AC5 e AC10.
  - `handler.writeRateLimited` (novo helper): resposta `429` padronizada com `Retry-After`. Serve todos os ACs de bloqueio.
  - Router em `cmd/api` (modificado): ordem dos middlewares e quais rotas recebem limite. Serve AC10.
  - Infra (docker compose, Traefik, Prometheus): rede com subnet e IPs fixos, Traefik sem confiar em forwarded headers vindos do cliente, instâncias da API sem portas publicadas, Prometheus com a regra de alerta. Serve AC3, AC5, AC6.

- Interface:
  ```go
  package service

  type Scope string

  const (
      ScopeCreate   Scope = "create"
      ScopeRedirect Scope = "redirect"
      ScopeAuthFail Scope = "authfail"
  )

  type Decision struct {
      Allowed    bool
      RetryAfter time.Duration // zero quando Allowed
  }

  func NewRateLimiter(rdb redis.Scripter, cfg config.RateLimitConfig, m *RateLimitMetrics, log *slog.Logger) *RateLimiter
  func (l *RateLimiter) Take(ctx context.Context, s Scope, id string) Decision // consome 1 token
  func (l *RateLimiter) Peek(ctx context.Context, s Scope, id string) Decision // não consome
  ```
  ```go
  package handler

  // Interface definida no consumidor, para testar os middlewares com um fake.
  type Limiter interface {
      Take(ctx context.Context, s service.Scope, id string) service.Decision
      Peek(ctx context.Context, s service.Scope, id string) service.Decision
  }

  type KeyFunc func(r *http.Request) (id string, ok bool)

  func ClientIP(trusted []netip.Prefix) func(http.Handler) http.Handler
  func ClientIPFromContext(ctx context.Context) string
  func RateLimit(l Limiter, s service.Scope, key KeyFunc) func(http.Handler) http.Handler
  func KeyByClientIP(r *http.Request) (string, bool)
  func KeyByUserID(r *http.Request) (string, bool)
  func Auth(users UserAuthenticator, l Limiter) func(http.Handler) http.Handler
  ```

- API contract:
  - Rotas com limite: `GET /{code}` (escopo `redirect`, por IP), `POST /links` (escopo `create`, por `user_id`), e todas as rotas autenticadas do dono para o escopo `authfail` (por IP, só tentativas com key inválida ou ausente gastam token).
  - Rotas sem limite: `GET /links`, `GET /links/{code}`, update, delete e restore do dono (com key válida), `/metrics`, `/healthz`.
  - Resposta de bloqueio, igual em todos os escopos:
    ```http
    HTTP/1.1 429 Too Many Requests
    Content-Type: application/json
    Retry-After: 12

    {"error": {"code": "rate_limited", "message": "limite de requisições excedido; tente de novo em 12 s"}}
    ```
    `Retry-After` é em segundos inteiros, arredondado para cima, mínimo `1`.
  - A ordem no `POST /links` é: authfail (Peek) → auth → create (Take) → validação do corpo. Por isso uma criação rejeitada por validação (`400`) já gastou o token (AC2), e uma requisição com key inválida gasta token do `authfail`, não do `create`.
  - Quando o IP está bloqueado no `authfail`, a resposta é `429` **mesmo com key válida**: a key não é testada. Isso segue o AC5 ("esse IP recebe o erro") e evita que a diferença `429`/`200` revele uma key válida durante um brute-force.

- Code samples:
  - Script Lua do token bucket (`token_bucket.lua`, embutido com `//go:embed`):
    ```lua
    -- KEYS[1] = rl:{scope}:{id}
    -- ARGV[1] = capacidade, ARGV[2] = recarga por segundo, ARGV[3] = custo (1 = Take, 0 = Peek)
    local capacity = tonumber(ARGV[1])
    local rate_ms  = tonumber(ARGV[2]) / 1000
    local cost     = tonumber(ARGV[3])

    local t   = redis.call('TIME')                                   -- relógio único para todas as instâncias
    local now = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000) -- ms (cabe em %.14g sem perder precisão)

    local s      = redis.call('HMGET', KEYS[1], 'tokens', 'ts')
    local tokens = tonumber(s[1]) or capacity                         -- chave ausente = balde cheio (AC7)
    local ts     = tonumber(s[2]) or now
    tokens = math.min(capacity, tokens + math.max(0, now - ts) * rate_ms)

    if tokens < 1 then
      return {0, math.ceil((1 - tokens) / rate_ms)}                   -- {negado, retry_ms}
    end
    if cost > 0 then
      tokens = tokens - cost
      redis.call('HSET', KEYS[1], 'tokens', tostring(tokens), 'ts', tostring(now))
      redis.call('PEXPIRE', KEYS[1], math.ceil(capacity / rate_ms))  -- expira quando estaria cheio de novo
    end
    return {1, 0}
    ```
    O tempo fica em milissegundos, não em microssegundos: o Lua do Redis converte número para string com `%.14g`, e um timestamp em µs (16 dígitos) perderia precisão no `HSET`.
  - `service.RateLimiter`:
    ```go
    //go:embed token_bucket.lua
    var tokenBucketLua string

    type RateLimiter struct {
        rdb      redis.Scripter
        script   *redis.Script // redis.NewScript(tokenBucketLua)
        buckets  map[Scope]config.BucketConfig
        timeout  time.Duration
        metrics  *RateLimitMetrics
        log      *slog.Logger
        degraded atomic.Bool
    }

    func (l *RateLimiter) Take(ctx context.Context, s Scope, id string) Decision { return l.run(ctx, s, id, "take", 1) }
    func (l *RateLimiter) Peek(ctx context.Context, s Scope, id string) Decision { return l.run(ctx, s, id, "peek", 0) }

    func (l *RateLimiter) run(ctx context.Context, s Scope, id, op string, cost int) Decision {
        b := l.buckets[s]
        rctx, cancel := context.WithTimeout(ctx, l.timeout)
        defer cancel()

        start := time.Now()
        res, err := l.script.Run(rctx, l.rdb, []string{"rl:" + string(s) + ":" + id},
            b.Capacity, b.RefillPerSec(), cost).Int64Slice()
        l.metrics.RedisDuration.WithLabelValues(string(s)).Observe(time.Since(start).Seconds())

        if err != nil {
            if errors.Is(ctx.Err(), context.Canceled) { // o cliente desistiu, não é queda do Redis
                return Decision{Allowed: true}
            }
            l.failOpen(s, op, err)
            return Decision{Allowed: true}
        }
        l.recovered()
        if res[0] == 1 {
            l.metrics.Decisions.WithLabelValues(string(s), op, "allowed").Inc()
            return Decision{Allowed: true}
        }
        l.metrics.Decisions.WithLabelValues(string(s), op, "limited").Inc()
        return Decision{Allowed: false, RetryAfter: time.Duration(res[1]) * time.Millisecond}
    }

    func (l *RateLimiter) failOpen(s Scope, op string, err error) {
        l.metrics.Decisions.WithLabelValues(string(s), op, "fail_open").Inc()
        if l.degraded.CompareAndSwap(false, true) {
            l.metrics.FailOpen.Set(1)
            l.log.Warn("rate limit em fail open: Redis indisponível", "scope", s, "err", err)
        }
    }

    func (l *RateLimiter) recovered() {
        if l.degraded.CompareAndSwap(true, false) {
            l.metrics.FailOpen.Set(0)
            l.log.Info("rate limit restaurado: Redis voltou")
        }
    }
    ```
  - `handler.ClientIP`:
    ```go
    func ClientIP(trusted []netip.Prefix) func(http.Handler) http.Handler {
        return func(next http.Handler) http.Handler {
            return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
                id := rateLimitID(resolveClientIP(r, trusted))
                next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), clientIPKey, id)))
            })
        }
    }

    func resolveClientIP(r *http.Request, trusted []netip.Prefix) netip.Addr {
        ap, err := netip.ParseAddrPort(r.RemoteAddr)
        if err != nil {
            return netip.Addr{} // rateLimitID vira "unknown"
        }
        remote := ap.Addr().Unmap()
        if !inAny(remote, trusted) {
            return remote // conexão direta: ignora qualquer X-Forwarded-For
        }
        // todos os valores do header, na ordem; para no primeiro item malformado lido da direita
        hops := parseForwardedFor(r.Header.Values("X-Forwarded-For"))
        for i := len(hops) - 1; i >= 0; i-- {
            if !inAny(hops[i], trusted) {
                return hops[i]
            }
        }
        return remote
    }

    func rateLimitID(ip netip.Addr) string {
        switch {
        case !ip.IsValid():
            return "unknown"
        case ip.Is6():
            p, _ := ip.Prefix(64) // um cliente IPv6 controla o /64 inteiro
            return p.String()
        default:
            return ip.String()
        }
    }
    ```
  - `handler.RateLimit` e as `KeyFunc`:
    ```go
    func RateLimit(l Limiter, s service.Scope, key KeyFunc) func(http.Handler) http.Handler {
        return func(next http.Handler) http.Handler {
            return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
                id, ok := key(r)
                if !ok {
                    slog.ErrorContext(r.Context(), "rate limit sem chave; verifique a ordem dos middlewares", "scope", s)
                    next.ServeHTTP(w, r)
                    return
                }
                if d := l.Take(r.Context(), s, id); !d.Allowed {
                    writeRateLimited(w, d.RetryAfter)
                    return // AC3: o RedirectHandler não roda, o clique não é enfileirado
                }
                next.ServeHTTP(w, r)
            })
        }
    }

    func KeyByClientIP(r *http.Request) (string, bool) { return ClientIPFromContext(r.Context()), true }

    func KeyByUserID(r *http.Request) (string, bool) {
        u, ok := UserFromContext(r.Context())
        return u.ID, ok // forma textual de users.id; rotacionar a key não zera o balde
    }
    ```
  - `handler.Authenticate` (só o trecho que esta story acrescenta):
    ```go
    func Auth(users UserAuthenticator, l Limiter) func(http.Handler) http.Handler {
        return func(next http.Handler) http.Handler {
            return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
                ctx, ip := r.Context(), ClientIPFromContext(r.Context())

                if d := l.Peek(ctx, service.ScopeAuthFail, ip); !d.Allowed {
                    writeRateLimited(w, d.RetryAfter) // IP bloqueado: a key nem é testada (AC5)
                    return
                }
                userID, err := users.Authenticate(ctx, bearerToken(r)) // UserService.Authenticate (story 1)
                if errors.Is(err, service.ErrUnauthorized) { // ausente, inválida, revogada ou rotacionada
                    if d := l.Take(ctx, service.ScopeAuthFail, ip); !d.Allowed {
                        writeRateLimited(w, d.RetryAfter)
                        return
                    }
                    writeError(w, http.StatusUnauthorized, "unauthorized", "API key ausente ou inválida")
                    return
                }
                // ... demais erros e next.ServeHTTP com o User no contexto, como definido na story de auth
            })
        }
    }
    ```
  - `handler.writeRateLimited`:
    ```go
    func writeRateLimited(w http.ResponseWriter, retry time.Duration) {
        secs := max(1, int(math.Ceil(retry.Seconds())))
        w.Header().Set("Retry-After", strconv.Itoa(secs))
        writeError(w, http.StatusTooManyRequests, "rate_limited",
            fmt.Sprintf("limite de requisições excedido; tente de novo em %d s", secs))
    }
    ```
  - Router (`cmd/api`):
    ```go
    r := chi.NewRouter()
    r.Use(handler.ClientIP(cfg.TrustedProxies)) // antes de tudo que usa IP

    r.Get("/healthz", health)
    r.Handle("/metrics", promhttp.Handler())

    r.With(handler.RateLimit(rl, service.ScopeRedirect, handler.KeyByClientIP)).
        Get("/{code}", redirectHandler)

    r.Route("/links", func(r chi.Router) {
        r.Use(handler.Authenticate(userService, rl))
        r.With(handler.RateLimit(rl, service.ScopeCreate, handler.KeyByUserID)).
            Post("/", createLinkHandler)
        r.Get("/", listLinksHandler)        // sem RateLimit (AC10)
        r.Get("/{code}", getLinkHandler)    // sem RateLimit (AC10)
        // update, delete e restore: idem, sem RateLimit
    })
    ```
  - `config` (trecho novo):
    ```go
    type BucketConfig struct {
        Capacity     int     // RATE_LIMIT_<SCOPE>_CAPACITY
        RefillPerMin float64 // RATE_LIMIT_<SCOPE>_REFILL_PER_MIN
    }

    func (b BucketConfig) RefillPerSec() float64 { return b.RefillPerMin / 60 }

    type RateLimitConfig struct {
        Create, Redirect, AuthFail BucketConfig
        RedisTimeout               time.Duration // RATE_LIMIT_REDIS_TIMEOUT, padrão 25ms
    }

    func loadBucket(scope string, def BucketConfig) (BucketConfig, error) {
        b := BucketConfig{
            Capacity:     envInt("RATE_LIMIT_"+scope+"_CAPACITY", def.Capacity),
            RefillPerMin: envFloat("RATE_LIMIT_"+scope+"_REFILL_PER_MIN", def.RefillPerMin),
        }
        if b.Capacity < 1 || b.RefillPerMin <= 0 {
            return b, fmt.Errorf("RATE_LIMIT_%s: capacidade >= 1 e recarga > 0", scope)
        }
        return b, nil
    }

    // TRUSTED_PROXY_CIDRS: lista separada por vírgula; vazio = nunca confiar em X-Forwarded-For
    func parseCIDRs(raw string) ([]netip.Prefix, error)
    ```
  - Infra (docker compose e Traefik, trecho):
    ```yaml
    networks:
      edge:
        ipam:
          config: [{ subnet: 172.28.0.0/16 }]

    services:
      traefik:
        networks: { edge: { ipv4_address: 172.28.0.10 } }
        command:
          - --entrypoints.web.address=:80
          # sem forwardedHeaders.trustedIPs: o Traefik descarta o X-Forwarded-For enviado
          # pelo cliente e grava o IP de origem da conexão
      api:
        # sem "ports:": só o Traefik alcança a API
        environment:
          TRUSTED_PROXY_CIDRS: 172.28.0.10/32
          RATE_LIMIT_REDIS_TIMEOUT: 25ms
      prometheus:
        volumes: ["./deploy/prometheus/alerts.yml:/etc/prometheus/alerts.yml:ro"]
    ```
    ```yaml
    # alerts.yml
    groups:
      - name: shortener-ratelimit
        rules:
          - alert: ShortenerRateLimitFailOpen
            expr: max(shortener_ratelimit_fail_open) == 1
            for: 1m
            labels: { severity: warning }
            annotations:
              summary: "Rate limit em fail open: Redis indisponível em pelo menos uma instância"
    ```

- Data/schema:
  - Postgres: nenhuma mudança.
  - Redis: um hash por balde, `rl:{scope}:{id}`, com os campos `tokens` (float em string) e `ts` (ms do `TIME` do Redis). `PEXPIRE` = `capacidade / recarga`: a chave só some quando o balde já estaria cheio, então a expiração não muda o resultado. Chave ausente = balde cheio.
  - `{id}`: `user_id` (create), IPv4 em texto ou prefixo IPv6 `/64` (redirect e authfail), ou `unknown` quando o `RemoteAddr` não pode ser lido.
  - Env novas: `RATE_LIMIT_{CREATE,REDIRECT,AUTHFAIL}_CAPACITY`, `RATE_LIMIT_{CREATE,REDIRECT,AUTHFAIL}_REFILL_PER_MIN`, `RATE_LIMIT_REDIS_TIMEOUT`, `TRUSTED_PROXY_CIDRS`. Os ACs com "5 por minuto" usam `CAPACITY=5` e `REFILL_PER_MIN=5`.

- Error handling:
  - Redis fora, timeout ou erro do script: `Decision{Allowed: true}` (fail open, AC8), com métrica e log de transição. O rate limit nunca gera `5xx`.
  - Contexto cancelado pelo cliente: deixa passar, sem contar como fail open.
  - Redis reiniciado (script sumiu do cache): `redis.Script.Run` recebe `NOSCRIPT` e repete com `EVAL` sozinho. O limite volta na primeira chamada que dá certo (AC9). Se o Redis reiniciou vazio, os baldes começam cheios.
  - Env inválida (capacidade < 1, recarga <= 0, CIDR malformado): a API não sobe e loga qual variável está errada.
  - `KeyFunc` sem chave (middleware na ordem errada): loga `ERROR` e deixa passar. É bug de wiring, e um teste do router cobre isso.
  - `X-Forwarded-For` malformado ou só com IPs confiáveis: usa `RemoteAddr`.

- Dependencies/integration points:
  - Story 2 (criação): `POST /links` recebe `RateLimit(create)` antes do handler. O handler não muda.
  - Story 3 (redirect): `GET /{code}` recebe `RateLimit(redirect)` antes do handler. Compartilha o cliente `go-redis` com o cache.
  - Story 3 (load test k6): para simular muitos IPs, um overlay do compose para o load test fixa o IP do k6 (ex.: `172.28.0.20`), põe esse IP em `--entrypoints.web.forwardedHeaders.trustedIPs` do Traefik **e** em `TRUSTED_PROXY_CIDRS` da API. Assim o k6 manda `X-Forwarded-For` falso e a API o aceita. Com os padrões (10/s por IP, pico 100), 5.000 req/s precisam de pelo menos 500 IPs distintos sem gerar `429`. O recomendado é ~5.000 IPs a ~1 req/s cada.
  - Story 4 (contador): o `429` acontece antes do `RedirectHandler`, então nunca chega ao `ClickCounter`.
  - Middleware de auth da API do dono (stories do dono): ganha a dependência `Limiter` e o par Peek/Take do `authfail`. O nome do erro de key inválida (`service.ErrUnauthorized` aqui) segue o que essa story definir.
  - Story 1 (CLI admin): rotação e reemissão mantêm o `users.id`, então trocar de key não zera o balde de criação.

- Non-functional requirements:
  - Latência: o redirect ganha 1 ida e volta ao Redis (EVALSHA, O(1)). Localmente isso fica bem abaixo de 1 ms e cabe no p99 < 100 ms. `RATE_LIMIT_REDIS_TIMEOUT=25ms` limita o pior caso quando o Redis trava.
  - Correção distribuída: o script é atômico e o relógio é o `TIME` do Redis. Assim não há corrida entre instâncias nem diferença de relógio entre elas (AC6, AC7). Precisa de Redis 7 (scripts com replicação por efeito, o que permite `TIME` antes de escritas). O compose usa `redis:7`.
  - Memória: uma chave por IP ou usuário ativo, com TTL curto (10 a 120 s pelos padrões). 100 mil IPs ativos ocupam cerca de 10 MB.
  - Eviction: se o Redis despejar uma chave `rl:*`, o balde volta cheio. O limite fica mais permissivo, nunca mais restritivo.
  - Pool do `go-redis`: dimensionado para 5.000 req/s com 2 chamadas Redis por redirect (rate limit e cache).

- Observability:
  - `shortener_ratelimit_decisions_total{scope, op="take|peek", result="allowed|limited|fail_open"}` (counter).
  - `shortener_ratelimit_fail_open` (gauge 0/1 por instância).
  - `shortener_ratelimit_redis_duration_seconds{scope}` (histogram, buckets de 0,5 ms a 50 ms).
  - Logs `slog` JSON: `WARN "rate limit em fail open..."` na transição ok→degradado (com `scope` e `err`), `INFO "rate limit restaurado..."` na volta. Nenhum log por requisição bloqueada; o contador cobre isso.
  - Alerta `ShortenerRateLimitFailOpen` (gauge = 1 por 1 min) no Prometheus do compose, visível em `/alerts`. Ambiente local, sem Alertmanager.

- Testes (como verificar os ACs):
  - `ClientIP`: testes de tabela com conexão direta e XFF falso (ignorado), Traefik confiável (usa o XFF), cadeia com vários proxies, XFF malformado e IPv6 `/64`.
  - `RateLimiter` contra um Redis real (testcontainers): AC1, AC2 e AC7 (N goroutines com o balde cheio, todas passam). Também um teste do `Retry-After`.
  - AC6: dois `httptest.Server` com o router completo, apontando para o mesmo Redis.
  - AC8 e AC9: parar o container do Redis (todas passam, gauge = 1), subir de novo (`429` volta, gauge = 0).
  - AC10: teste do router: com o balde de create vazio, list, get, update, delete e restore respondem sem `429`.

- Security/permissions:
  - IP real: só `X-Forwarded-For` vindo de `TRUSTED_PROXY_CIDRS` é aceito (o padrão vazio nunca confia). As instâncias da API não publicam portas no host. Isso também impede que o gateway do Docker, com IP dentro da subnet, envie XFF falso. O `middleware.RealIP` do chi fica proibido.
  - Brute-force: o `Peek` de `authfail` antes de testar a key fecha o oráculo (`429` vs `200`). Keys ausentes, inválidas, revogadas e antigas (rotacionadas) contam como falha. Um usuário legítimo atrás do mesmo IP de um atacante bloqueado também recebe `429` até o balde recarregar. É a leitura literal do AC5.
  - IPv6: agrupar por `/64` impede que um cliente troque de endereço dentro da própria rede para escapar do limite.
  - O limite de criação é por `user_id`, não pelo hash da key, então rotacionar a key não dá uma cota nova.
