# User Story 2

- **Summary:** Dono cria link curto com validade para compartilhar URLs longas por tempo limitado

## Use Case

- **As a** dono de links (dev integrador) com API key válida
- **I want to** enviar uma URL longa, com uma expiração opcional, e receber um link curto
- **so that** eu compartilhe um link fácil que funciona só pelo tempo que eu escolher

## Regras (PRD §5 Criação de link)

- O code é aleatório em base62, com 7 caracteres, e nunca é reutilizado.
- A API aceita só `http` e `https`.
- A API rejeita uma URL cujo host é o do próprio shortener, sem diferenciar maiúsculas e em qualquer porta. A API aceita links de outros encurtadores.
- Quando o dono envia a mesma URL de novo, a API gera um code novo.
- A expiração padrão é de 7 dias.
- A expiração customizada tem de ser pelo menos 1 minuto no futuro e no máximo `created_at + 30 dias`. O teto conta como válido.
- Toda tentativa de criação, mesmo as rejeitadas, gasta cota do rate limit (ver Story 9).

## Story Flow

```mermaid
flowchart TD
    A(["Dono envia POST /links com Authorization: Bearer"]) --> B["ClientIP: resolve o IP do cliente"]
    B --> C{"AuthMiddleware: key presente, válida e usuário ativo?"}
    C -->|não| C1["Registra falha em rl:authfail:{ip} (Story 9)"]
    C1 --> C2(["401 unauthorized"])
    C -->|sim| D{"CreateRateLimit: há token em rl:create:{user_id}?"}
    D -->|não| D1(["429 rate_limited com Retry-After"])
    D -->|"sim, ou Redis fora (fail open)"| E{"CreateLinkHandler: corpo JSON válido?"}
    E -->|não| E1(["400 invalid_json"])
    E -->|sim| F{"URLValidator: até 2048 bytes?"}
    F -->|não| F1(["422 url_too_long"])
    F -->|sim| G{"url.Parse ok?"}
    G -->|não| G1(["422 invalid_url"])
    G -->|sim| H{"Esquema é http ou https?"}
    H -->|não| H1(["422 unsupported_scheme"])
    H -->|sim| I{"Sem espaços e com host?"}
    I -->|não| G1
    I -->|sim| J{"Host igual ao host do shortener, sem caixa e sem porta?"}
    J -->|sim| J1(["422 self_referencing_url"])
    J -->|não| K{"ExpirationPolicy: expires_at informado?"}
    K -->|não| K1["expires_at = created_at + 7 dias"]
    K -->|sim| L{"expires_at antes de now + 1 min?"}
    L -->|sim| L1(["422 expires_too_soon"])
    L -->|não| M{"expires_at depois de created_at + 30 dias?"}
    M -->|sim| M1(["422 expires_too_far"])
    M -->|não| N["Usa o expires_at informado"]
    K1 --> O["CodeGenerator: code base62 de 7 caracteres via crypto/rand"]
    N --> O
    O --> P["LinkRepository.Insert: INSERT ... ON CONFLICT (code) DO NOTHING"]
    P --> Q{"Linha inserida?"}
    Q -->|"não: code já existe, inclusive deletado"| R{"Tentativas abaixo de 5?"}
    R -->|sim| O
    R -->|não| R1(["500 internal_error"])
    Q -->|sim| S(["201 Created com o Link: code, short_url, expires_at, status active"])

    classDef ok fill:#90EE90,stroke:#333,stroke-width:2px,color:darkgreen
    classDef err fill:#FFB6C1,stroke:#DC143C,stroke-width:2px,color:black
    classDef step fill:#87CEEB,stroke:#333,stroke-width:2px,color:darkblue
    classDef decision fill:#FFD700,stroke:#333,stroke-width:2px,color:black
    class A,S ok
    class C2,D1,E1,F1,G1,H1,J1,L1,M1,R1 err
    class B,C1,K1,N,O,P step
    class C,D,E,F,G,H,I,J,K,L,M,Q,R decision
```

## Acceptance Criteria

### Cenário: criar link com expiração padrão
- **Dado:** sou um dono com key válida
- **Quando:** crio um link para `https://exemplo.com/pagina` sem informar a expiração
- **Então:** recebo code, short_url e `expires_at` igual a `created_at + 7 dias`

```mermaid
sequenceDiagram
    autonumber
    actor Dono
    participant MW as AuthMiddleware + CreateRateLimit
    participant H as CreateLinkHandler
    participant S as LinkService
    participant V as URLValidator
    participant P as ExpirationPolicy
    participant G as CodeGenerator
    participant R as LinkRepository
    participant Redis
    participant DB as Postgres

    Dono->>MW: POST /links com Bearer key e original_url https://exemplo.com/pagina, sem expires_at
    MW->>DB: busca api_key pelo hash da key (usuário ativo)
    DB-->>MW: user_id
    MW->>Redis: EVALSHA token bucket em rl:create:{user_id}
    Redis-->>MW: permitido
    MW->>H: request com user_id no context
    H->>S: Create(ctx, CreateLinkInput com ExpiresAt nil)
    S->>S: now = clock.Now() truncado em microssegundos, created_at = now
    S->>V: Validate(original_url)
    V-->>S: URL válida
    S->>P: Resolve(created_at, now, nil)
    P-->>S: expires_at = created_at + 7 dias
    S->>G: Generate()
    G-->>S: code aleatório base62 de 7 caracteres
    S->>R: Insert(NewLink)
    R->>DB: INSERT INTO links ... ON CONFLICT (code) DO NOTHING RETURNING
    DB-->>R: 1 linha
    R-->>S: Link
    S-->>H: Link
    H-->>Dono: 201 Created com code, short_url, created_at e expires_at = created_at + 7 dias
```

### Cenário: criar link com expiração customizada válida
- **Dado:** sou um dono com key válida
- **Quando:** crio um link com `expires_at` em 10 dias
- **Então:** o link é criado com essa expiração

```mermaid
sequenceDiagram
    autonumber
    actor Dono
    participant MW as AuthMiddleware + CreateRateLimit
    participant H as CreateLinkHandler
    participant S as LinkService
    participant V as URLValidator
    participant P as ExpirationPolicy
    participant G as CodeGenerator
    participant R as LinkRepository
    participant DB as Postgres

    Dono->>MW: POST /links com original_url e expires_at = agora + 10 dias (RFC 3339)
    MW->>H: key válida e token de criação consumido, user_id no context
    H->>H: time.Parse(RFC3339Nano, expires_at)
    H->>S: Create(ctx, CreateLinkInput com ExpiresAt = agora + 10 dias)
    S->>V: Validate(original_url)
    V-->>S: URL válida
    S->>P: Resolve(created_at, now, expires_at)
    P->>P: não é antes de now + 1 min e não passa de created_at + 30 dias
    P-->>S: expires_at informado, truncado em microssegundos
    S->>G: Generate()
    G-->>S: code
    S->>R: Insert(NewLink)
    R->>DB: INSERT INTO links ... ON CONFLICT (code) DO NOTHING RETURNING
    DB-->>R: 1 linha
    R-->>S: Link
    S-->>H: Link
    H-->>Dono: 201 Created com expires_at igual ao informado
```

### Cenário: teto de 30 dias é inclusivo
- **Dado:** sou um dono com key válida
- **Quando:** crio um link com `expires_at` exatamente em `created_at + 30 dias`
- **Então:** o link é criado

```mermaid
sequenceDiagram
    autonumber
    actor Dono
    participant MW as AuthMiddleware + CreateRateLimit
    participant H as CreateLinkHandler
    participant S as LinkService
    participant C as Clock
    participant V as URLValidator
    participant P as ExpirationPolicy
    participant R as LinkRepository
    participant DB as Postgres

    Dono->>MW: POST /links com expires_at = T + 30 dias
    MW->>H: key válida e token de criação consumido
    H->>S: Create(ctx, CreateLinkInput com ExpiresAt = T + 30 dias)
    S->>C: Now()
    C-->>S: T (fixo no teste), created_at = T
    S->>V: Validate(original_url)
    V-->>S: URL válida
    S->>P: Resolve(T, T, T + 30 dias)
    P->>P: expires_at.After(created_at + 720h) é false, teto inclusivo
    P-->>S: expires_at = T + 30 dias
    S->>R: Insert(NewLink com code gerado)
    R->>DB: INSERT com CHECK expires_at <= created_at + interval 30 days
    DB-->>R: 1 linha
    R-->>S: Link
    S-->>H: Link
    H-->>Dono: 201 Created com expires_at = created_at + 30 dias
```

### Cenário: expiração acima do teto é rejeitada
- **Dado:** sou um dono com key válida
- **Quando:** crio um link com `expires_at` em 31 dias
- **Então:** a criação é rejeitada com uma mensagem clara sobre o limite de 30 dias

```mermaid
sequenceDiagram
    autonumber
    actor Dono
    participant MW as AuthMiddleware + CreateRateLimit
    participant H as CreateLinkHandler
    participant S as LinkService
    participant V as URLValidator
    participant P as ExpirationPolicy

    Dono->>MW: POST /links com expires_at = agora + 31 dias
    MW->>H: key válida e token de criação consumido (a tentativa conta na cota)
    H->>S: Create(ctx, CreateLinkInput com ExpiresAt = agora + 31 dias)
    S->>V: Validate(original_url)
    V-->>S: URL válida
    S->>P: Resolve(created_at, now, expires_at)
    P->>P: expires_at.After(created_at + 720h) é true
    P-->>S: ErrExpiresTooFar
    S-->>H: ValidationError expires_too_far, sem gerar code e sem INSERT
    H-->>Dono: 422 com error.code expires_too_far e mensagem sobre o limite de 30 dias a partir da criação
```

### Cenário: expiração com menos de 1 minuto é rejeitada
- **Dado:** sou um dono com key válida
- **Quando:** crio um link com `expires_at` 30 segundos no futuro, ou no passado
- **Então:** a criação é rejeitada com uma mensagem clara sobre a vida mínima de 1 minuto

```mermaid
sequenceDiagram
    autonumber
    actor Dono
    participant MW as AuthMiddleware + CreateRateLimit
    participant H as CreateLinkHandler
    participant S as LinkService
    participant V as URLValidator
    participant P as ExpirationPolicy

    Dono->>MW: POST /links com expires_at = agora + 30 s (ou uma data no passado)
    MW->>H: key válida e token de criação consumido
    H->>S: Create(ctx, CreateLinkInput com ExpiresAt informado)
    S->>V: Validate(original_url)
    V-->>S: URL válida
    S->>P: Resolve(created_at, now, expires_at)
    P->>P: expires_at.Before(now + 1 min) é true (vale para 30 s e para o passado)
    P-->>S: ErrExpiresTooSoon
    S-->>H: ValidationError expires_too_soon, sem gerar code e sem INSERT
    H-->>Dono: 422 com error.code expires_too_soon e mensagem sobre a vida mínima de 1 minuto
```

### Cenário: esquema não permitido é rejeitado
- **Dado:** sou um dono com key válida
- **Quando:** crio um link para `javascript:alert(1)`, `ftp://...` ou `data:...`
- **Então:** a criação é rejeitada com uma mensagem dizendo que só `http` e `https` são aceitos

```mermaid
sequenceDiagram
    autonumber
    actor Dono
    participant MW as AuthMiddleware + CreateRateLimit
    participant H as CreateLinkHandler
    participant S as LinkService
    participant V as URLValidator

    Dono->>MW: POST /links com original_url javascript:alert(1) (mesmo caminho para ftp e data)
    MW->>H: key válida e token de criação consumido
    H->>S: Create(ctx, CreateLinkInput)
    S->>V: Validate(original_url)
    V->>V: tamanho até 2048 bytes, url.Parse sem erro
    V->>V: strings.ToLower(u.Scheme) = javascript, fora de http e https
    V-->>S: ErrUnsupportedScheme
    S-->>H: ValidationError unsupported_scheme, sem gerar code e sem INSERT
    H-->>Dono: 422 com error.code unsupported_scheme e mensagem de que só http e https são aceitos
```

### Cenário: auto-referência é rejeitada
- **Dado:** o host do shortener é `sho.rt`
- **Quando:** crio um link para `https://SHO.RT:8080/abc1234`
- **Então:** a criação é rejeitada com uma mensagem dizendo que o link não pode apontar para o próprio shortener

```mermaid
sequenceDiagram
    autonumber
    participant Cfg as config (env PUBLIC_BASE_URL)
    actor Dono
    participant MW as AuthMiddleware + CreateRateLimit
    participant H as CreateLinkHandler
    participant S as LinkService
    participant V as URLValidator

    Cfg->>V: na subida, NewURLValidator(selfHost = sho.rt), vindo de PUBLIC_BASE_URL=https://sho.rt
    Dono->>MW: POST /links com original_url https://SHO.RT:8080/abc1234
    MW->>H: key válida e token de criação consumido
    H->>S: Create(ctx, CreateLinkInput)
    S->>V: Validate(original_url)
    V->>V: url.Parse ok, esquema https, sem espaços, com host
    V->>V: u.Hostname() = SHO.RT (porta removida), sem ponto final
    V->>V: strings.EqualFold(SHO.RT, sho.rt) é true
    V-->>S: ErrSelfReference
    S-->>H: ValidationError self_referencing_url, sem gerar code e sem INSERT
    H-->>Dono: 422 com error.code self_referencing_url e mensagem de que o link não pode apontar para o próprio shortener
```

### Cenário: outro encurtador é aceito
- **Dado:** sou um dono com key válida
- **Quando:** crio um link para `https://bit.ly/xyz`
- **Então:** o link é criado

```mermaid
sequenceDiagram
    autonumber
    actor Dono
    participant MW as AuthMiddleware + CreateRateLimit
    participant H as CreateLinkHandler
    participant S as LinkService
    participant V as URLValidator
    participant P as ExpirationPolicy
    participant G as CodeGenerator
    participant R as LinkRepository
    participant DB as Postgres

    Dono->>MW: POST /links com original_url https://bit.ly/xyz
    MW->>H: key válida e token de criação consumido
    H->>S: Create(ctx, CreateLinkInput)
    S->>V: Validate(original_url)
    V->>V: esquema https, u.Hostname() = bit.ly, diferente de sho.rt
    V->>V: sem lista de bloqueio de outros encurtadores
    V-->>S: URL válida
    S->>P: Resolve(created_at, now, nil)
    P-->>S: expires_at = created_at + 7 dias
    S->>G: Generate()
    G-->>S: code
    S->>R: Insert(NewLink)
    R->>DB: INSERT INTO links ... ON CONFLICT (code) DO NOTHING RETURNING
    DB-->>R: 1 linha
    R-->>S: Link
    S-->>H: Link
    H-->>Dono: 201 Created com original_url https://bit.ly/xyz
```

### Cenário: mesma URL duas vezes gera dois links
- **Dado:** já criei um link para `https://exemplo.com`
- **Quando:** crio outro link para a mesma URL
- **Então:** recebo um code diferente, com expiração e contador próprios

```mermaid
sequenceDiagram
    autonumber
    actor Dono
    participant MW as AuthMiddleware + CreateRateLimit
    participant H as CreateLinkHandler
    participant S as LinkService
    participant V as URLValidator
    participant P as ExpirationPolicy
    participant G as CodeGenerator
    participant R as LinkRepository
    participant DB as Postgres

    Note over DB: já existe o link Kp4Xz9a para https://exemplo.com
    Dono->>MW: POST /links com original_url https://exemplo.com
    MW->>H: key válida e token de criação consumido
    H->>S: Create(ctx, CreateLinkInput)
    S->>V: Validate(original_url)
    V-->>S: URL válida
    Note over S: não há busca por original_url, cada criação é um link novo
    S->>P: Resolve(created_at, now, nil)
    P-->>S: expires_at = created_at desta criação + 7 dias
    S->>G: Generate()
    G-->>S: code novo, por exemplo Zt8qL2m
    S->>R: Insert(NewLink)
    R->>DB: INSERT de linha nova com click_count 0 e last_clicked_at nulo
    DB-->>R: 1 linha
    R-->>S: Link
    S-->>H: Link
    H-->>Dono: 201 Created com code Zt8qL2m, expires_at próprio e click_count 0
```

### Cenário: code nunca é reutilizado
- **Dado:** existe um link deletado com o code `aB3dE9x`
- **Quando:** qualquer criação nova gera um code
- **Então:** o code novo nunca é `aB3dE9x`

```mermaid
sequenceDiagram
    autonumber
    actor Dono
    participant MW as AuthMiddleware + CreateRateLimit
    participant H as CreateLinkHandler
    participant S as LinkService
    participant G as CodeGenerator
    participant R as LinkRepository
    participant DB as Postgres

    Note over DB: links tem aB3dE9x com deleted_at preenchido, a linha nunca é apagada
    Dono->>MW: POST /links com URL válida
    MW->>H: key válida e token de criação consumido
    H->>S: Create(ctx, CreateLinkInput)
    Note over S: URL e expires_at já validados
    S->>G: Generate() na tentativa 1
    G-->>S: aB3dE9x
    S->>R: Insert(NewLink com code aB3dE9x)
    R->>DB: INSERT INTO links ... ON CONFLICT (code) DO NOTHING RETURNING
    DB-->>R: 0 linhas, a PK links.code já existe
    R-->>S: ErrCodeTaken
    S->>S: incrementa shortener_link_code_collisions_total
    S->>G: Generate() na tentativa 2 de no máximo 5
    G-->>S: Q7mPz2k
    S->>R: Insert(NewLink com code Q7mPz2k)
    R->>DB: INSERT INTO links ... ON CONFLICT (code) DO NOTHING RETURNING
    DB-->>R: 1 linha
    R-->>S: Link
    S-->>H: Link
    H-->>Dono: 201 Created com code Q7mPz2k
```

### Cenário: sem key válida a criação é negada
- **Dado:** não envio API key, ou envio uma key inválida
- **Quando:** tento criar um link
- **Então:** o acesso é negado

**Sem header `Authorization`**

```mermaid
sequenceDiagram
    autonumber
    actor Dono
    participant RIP as ClientIP
    participant A as AuthMiddleware
    participant Redis
    participant H as CreateLinkHandler

    Dono->>RIP: POST /links sem header Authorization
    RIP->>A: request com IP real do cliente no context
    A->>A: header ausente, sem prefixo Bearer
    A->>Redis: EVALSHA token bucket em rl:authfail:{ip} (Story 9)
    Redis-->>A: permitido, ainda há cota de falha
    A-->>Dono: 401 com WWW-Authenticate Bearer e error.code unauthorized
    Note over H: o handler não roda, nada é validado nem gravado, rl:create não é tocado
```

**Com key inválida**

```mermaid
sequenceDiagram
    autonumber
    actor Dono
    participant RIP as ClientIP
    participant A as AuthMiddleware
    participant DB as Postgres
    participant Redis
    participant H as CreateLinkHandler

    Dono->>RIP: POST /links com Authorization Bearer de uma key que não existe
    RIP->>A: request com IP real do cliente no context
    A->>A: calcula o hash da key recebida
    A->>DB: busca api_key ativa pelo hash
    DB-->>A: nenhuma linha
    A->>Redis: EVALSHA token bucket em rl:authfail:{ip} (Story 9)
    Redis-->>A: permitido, ainda há cota de falha
    A-->>Dono: 401 com WWW-Authenticate Bearer e error.code unauthorized
    Note over H: o handler não roda, nada é validado nem gravado, rl:create não é tocado
```

## Implementation Details

Feature nova: não existe código no repositório ainda. O plano segue o `technical-baseline.md` (chi, pgx + sqlc, goose, camadas `handler` / `service` / `repository`, erro JSON padrão, auth por `Authorization: Bearer`).

Decisões que fecham os 🔧 desta story:

- **Como o sistema conhece o próprio host:** pela env `PUBLIC_BASE_URL` (ex.: `https://sho.rt`), lida e validada pelo `config` na subida. O host normalizado (minúsculas, sem porta, sem ponto final) vai para o `URLValidator`. A mesma URL base monta o `short_url`. O sistema nunca usa o header `Host` da requisição, porque o cliente pode forjá-lo e o Traefik pode reescrevê-lo.
- **Tamanho máximo de URL:** 2048 bytes da string recebida, checado antes do parse. É o limite de fato da web (sitemaps, navegadores antigos) e limita o tamanho da linha e da entrada `link:{code}` no cache.
- **URL malformada:** erro do `url.Parse`, esquema vazio, host vazio (`http:///x`, `https://:8080`) ou qualquer caractere de espaço (`unicode.IsSpace`) em qualquer ponto da string fazem a URL ser rejeitada. Não há trim nem reescrita: o `original_url` é gravado byte a byte como foi enviado, para o destino divulgado ser exatamente o que o dono mandou. Ordem: obrigatório → tamanho → parse → esquema → espaços e host → auto-referência. Assim, `javascript:`, `ftp:` e `data:` sempre caem em `unsupported_scheme`, mesmo com espaços no conteúdo.
- **Colisão de code:** `INSERT ... ON CONFLICT (code) DO NOTHING RETURNING`. Se nenhuma linha volta, o code já existe (ativo ou deletado). O service gera outro code, com até 5 tentativas. Se todas colidirem, a resposta é `500`. Como não há remoção física e `code` é a PK, um code deletado nunca volta a ser usado.

- **Classes/modules:**
  - `config.Config`: novo campo `PublicBaseURL` (*url.URL) e método `SelfHost()`. Falha na subida se a env estiver ausente ou inválida. Serve AC1–AC3 e AC8–AC10 (`short_url`) e AC7.
  - `service.URLValidator` (novo): tamanho, parse, esquema, espaços, host e auto-referência. Serve AC6, AC7 e AC8.
  - `service.ExpirationPolicy` (novo): padrão de 7 dias, vida mínima de 1 minuto, teto inclusivo de `created_at + 30 dias`. Fica separado para a Story 6 usar as mesmas regras no update. Serve AC1–AC5.
  - `service.CodeGenerator` (interface) + `service.RandomBase62` (novo): 7 caracteres base62 via `crypto/rand`, com rejection sampling para não ter viés de módulo. Serve AC1, AC9 e AC10.
  - `service.Clock` (interface) + `SystemClock`: o `now` vem daqui, o que permite um relógio fixo no teste do teto exato. Serve AC3 e AC5.
  - `service.LinkService.Create` (novo método no `LinkService` do baseline): orquestra validação → expiração → geração do code com retry → insert. Serve todos os ACs.
  - `service.ValidationError` + erros sentinela (`ErrInvalidURL`, `ErrURLTooLong`, `ErrUnsupportedScheme`, `ErrSelfReference`, `ErrExpiresTooSoon`, `ErrExpiresTooFar`), `ErrCodeTaken` e `ErrCodeSpaceExhausted`. Serve AC4–AC7 e AC10.
  - `repository.LinkRepository.Insert` (novo) sobre a query sqlc `InsertLink`. Converte `pgx.ErrNoRows` em `service.ErrCodeTaken`. Serve AC1–AC3 e AC8–AC10.
  - `handler.LinkHandler.Create` (novo): `POST /links`. Faz o decode estrito do JSON, o parse do `expires_at`, o mapeamento de erros e responde 201. Serve todos os ACs.
  - `handler.LinkResponse` (presenter): monta `short_url` e `status`. É o mesmo formato que a Story 5 devolve em `GET /links` e `GET /links/{code}`. Serve AC1–AC3 e AC8–AC10.
  - Wiring do router chi: `ClientIP` → `Auth` → `RateLimit(create)` → `LinkHandler.Create`. Serve AC11 e a regra "toda tentativa gasta cota".
  - Migration goose da tabela `links`. Serve AC10 (unicidade) e todos os ACs de criação.

- **Interface:**
  ```go
  // service
  type Clock interface{ Now() time.Time }

  type CodeGenerator interface{ Generate() (string, error) }

  type LinkRepository interface {
      Insert(ctx context.Context, n NewLink) (Link, error) // ErrCodeTaken se o code já existe
  }

  type CreateLinkInput struct {
      OwnerID     UserID     // vem só do context de auth
      OriginalURL string
      ExpiresAt   *time.Time // nil = padrão de 7 dias
  }

  func NewURLValidator(selfHost string) *URLValidator
  func (v *URLValidator) Validate(raw string) error

  func (ExpirationPolicy) Resolve(createdAt, now time.Time, requested *time.Time) (time.Time, error)

  func (s *LinkService) Create(ctx context.Context, in CreateLinkInput) (Link, error)

  // handler
  func (h *LinkHandler) Create(w http.ResponseWriter, r *http.Request)
  ```
  `UserID` é o tipo de `users.id` definido na Story 1.

- **API contract:**
  - Request:
    ```http
    POST /links
    Authorization: Bearer <api_key>
    Content-Type: application/json

    {"original_url": "https://exemplo.com/pagina", "expires_at": "2026-11-30T12:00:00Z"}
    ```
    - `original_url` (string, obrigatório).
    - `expires_at` (string RFC 3339 com fuso, opcional). Ausente ou `null` = padrão de 7 dias.
    - Campos desconhecidos (`owner_id`, `code`, `click_count`...) → `400`.
    - Corpo com no máximo 8 KiB.
  - Resposta de sucesso:
    ```http
    HTTP/1.1 201 Created
    Location: /links/aB3dE9x
    Content-Type: application/json

    {
      "code": "aB3dE9x",
      "short_url": "https://sho.rt/aB3dE9x",
      "original_url": "https://exemplo.com/pagina",
      "created_at": "2026-11-20T12:00:00.123456Z",
      "expires_at": "2026-11-27T12:00:00.123456Z",
      "click_count": 0,
      "last_clicked_at": null,
      "status": "active"
    }
    ```
    Datas sempre em UTC, com precisão de microssegundos (a mesma do Postgres).
  - Erros (formato do baseline `{"error": {"code", "message"}}`):

    | Status | `error.code` | Quando | AC |
    |---|---|---|---|
    | 401 | `unauthorized` | key ausente, inválida ou de usuário revogado. Mesma resposta nos três casos. Header `WWW-Authenticate: Bearer`. | AC11 |
    | 429 | `rate_limited` | cota de `rl:create:{user_id}` ou `rl:authfail:{ip}` esgotada. Header `Retry-After` (Story 9). | Story 9 |
    | 413 | `request_too_large` | corpo acima de 8 KiB | — |
    | 400 | `invalid_json` | JSON malformado ou com campo desconhecido | — |
    | 422 | `invalid_url` | `original_url` ausente, parse falhou, sem host, com espaço | — |
    | 422 | `url_too_long` | `original_url` acima de 2048 bytes | — |
    | 422 | `unsupported_scheme` | esquema diferente de `http` e `https` | AC6 |
    | 422 | `self_referencing_url` | host igual ao do shortener | AC7 |
    | 400 | `invalid_expires_at` | `expires_at` fora do formato RFC 3339 | — |
    | 422 | `expires_too_soon` | `expires_at` antes de `now + 1 min` (inclui o passado) | AC5 |
    | 422 | `expires_too_far` | `expires_at` depois de `created_at + 30 dias` | AC4 |
    | 503 | `service_unavailable` | Postgres inacessível ou timeout | — |
    | 500 | `internal_error` | 5 colisões seguidas ou erro inesperado | AC10 (caso extremo) |

    O `message` é texto para humanos. O contrato estável é o `code`.

- **Code samples:**
  - `config`: URL base pública e host próprio.
    ```go
    func parsePublicBaseURL(raw string) (*url.URL, error) {
        u, err := url.Parse(raw)
        if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
            (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
            return nil, fmt.Errorf("PUBLIC_BASE_URL inválida: %q", raw)
        }
        u.Path = ""
        return u, nil
    }

    func (c Config) SelfHost() string { return service.NormalizeHost(c.PublicBaseURL.Hostname()) }
    ```
  - `service.URLValidator`:
    ```go
    const MaxURLBytes = 2048

    func NormalizeHost(h string) string { return strings.TrimSuffix(strings.ToLower(h), ".") }

    func (v *URLValidator) Validate(raw string) error {
        if raw == "" {
            return ErrInvalidURL
        }
        if len(raw) > MaxURLBytes {
            return ErrURLTooLong
        }
        u, err := url.Parse(raw)
        if err != nil {
            return ErrInvalidURL
        }
        switch strings.ToLower(u.Scheme) {
        case "http", "https":
        default:
            return ErrUnsupportedScheme // javascript:, ftp:, data:, sem esquema
        }
        if strings.ContainsFunc(raw, unicode.IsSpace) || u.Hostname() == "" {
            return ErrInvalidURL
        }
        if NormalizeHost(u.Hostname()) == v.selfHost { // Hostname() já remove a porta
            return ErrSelfReference
        }
        return nil // outros encurtadores (bit.ly etc.) passam
    }
    ```
  - `service.ExpirationPolicy` (reusada pela Story 6):
    ```go
    const (
        DefaultTTL  = 7 * 24 * time.Hour
        MinLifetime = time.Minute
        MaxTTL      = 30 * 24 * time.Hour // 720h, sem efeito de horário de verão
    )

    func (ExpirationPolicy) Resolve(createdAt, now time.Time, requested *time.Time) (time.Time, error) {
        if requested == nil {
            return createdAt.Add(DefaultTTL), nil
        }
        exp := requested.UTC().Truncate(time.Microsecond)
        if exp.Before(now.Add(MinLifetime)) { // exatamente now+1min é válido
            return time.Time{}, ErrExpiresTooSoon
        }
        if exp.After(createdAt.Add(MaxTTL)) { // teto inclusivo
            return time.Time{}, ErrExpiresTooFar
        }
        return exp, nil
    }
    ```
  - `service.RandomBase62`:
    ```go
    const base62 = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
    const CodeLength = 7

    func (RandomBase62) Generate() (string, error) {
        var out [CodeLength]byte
        var buf [16]byte
        for n := 0; n < CodeLength; {
            if _, err := rand.Read(buf[:]); err != nil { // crypto/rand
                return "", err
            }
            for _, b := range buf {
                if b >= 248 { // 248 = 62*4: descarta para não ter viés de módulo
                    continue
                }
                out[n] = base62[b%62]
                if n++; n == CodeLength {
                    break
                }
            }
        }
        return string(out[:]), nil
    }
    ```
  - `service.LinkService.Create`:
    ```go
    const maxCodeAttempts = 5

    func (s *LinkService) Create(ctx context.Context, in CreateLinkInput) (Link, error) {
        if err := s.urls.Validate(in.OriginalURL); err != nil {
            return Link{}, err
        }
        now := s.clock.Now().UTC().Truncate(time.Microsecond) // created_at = now, mesma precisão do Postgres
        expiresAt, err := s.expiration.Resolve(now, now, in.ExpiresAt)
        if err != nil {
            return Link{}, err
        }
        for attempt := 1; attempt <= maxCodeAttempts; attempt++ {
            code, err := s.codes.Generate()
            if err != nil {
                return Link{}, fmt.Errorf("generate code: %w", err)
            }
            link, err := s.repo.Insert(ctx, NewLink{
                Code: code, OwnerID: in.OwnerID, OriginalURL: in.OriginalURL,
                CreatedAt: now, ExpiresAt: expiresAt,
            })
            if errors.Is(err, ErrCodeTaken) {
                s.metrics.CodeCollision()
                continue // code existe (ativo ou deletado): nunca reutiliza
            }
            if err != nil {
                return Link{}, fmt.Errorf("insert link: %w", err)
            }
            return link, nil
        }
        return Link{}, ErrCodeSpaceExhausted
    }
    ```
    Não há busca por `original_url`: a mesma URL enviada de novo gera outro link (AC9).
  - `repository.LinkRepository.Insert`:
    ```go
    func (r *LinkRepository) Insert(ctx context.Context, n service.NewLink) (service.Link, error) {
        row, err := r.q.InsertLink(ctx, sqlc.InsertLinkParams{
            Code: n.Code, OwnerID: n.OwnerID, OriginalUrl: n.OriginalURL,
            CreatedAt: n.CreatedAt, ExpiresAt: n.ExpiresAt,
        })
        if errors.Is(err, pgx.ErrNoRows) { // ON CONFLICT DO NOTHING não devolveu linha
            return service.Link{}, service.ErrCodeTaken
        }
        if err != nil {
            return service.Link{}, err
        }
        return toServiceLink(row), nil
    }
    ```
  - `handler.LinkHandler.Create`:
    ```go
    const maxCreateBody = 8 << 10

    type createLinkRequest struct {
        OriginalURL string  `json:"original_url"`
        ExpiresAt   *string `json:"expires_at"`
    }

    func (h *LinkHandler) Create(w http.ResponseWriter, r *http.Request) {
        r.Body = http.MaxBytesReader(w, r.Body, maxCreateBody)
        dec := json.NewDecoder(r.Body)
        dec.DisallowUnknownFields()
        var req createLinkRequest
        if err := dec.Decode(&req); err != nil {
            var tooBig *http.MaxBytesError
            if errors.As(err, &tooBig) {
                writeError(w, http.StatusRequestEntityTooLarge, "request_too_large", "corpo acima de 8 KiB")
                return
            }
            writeError(w, http.StatusBadRequest, "invalid_json", "corpo JSON inválido")
            return
        }
        in := service.CreateLinkInput{OwnerID: auth.UserIDFrom(r.Context()), OriginalURL: req.OriginalURL}
        if req.ExpiresAt != nil {
            t, err := time.Parse(time.RFC3339Nano, *req.ExpiresAt)
            if err != nil {
                writeError(w, http.StatusBadRequest, "invalid_expires_at",
                    "expires_at deve estar em RFC 3339 com fuso, ex.: 2026-11-30T12:00:00Z")
                return
            }
            in.ExpiresAt = &t
        }
        link, err := h.links.Create(r.Context(), in)
        if err != nil {
            h.writeServiceError(w, r, err)
            return
        }
        w.Header().Set("Location", "/links/"+link.Code)
        writeJSON(w, http.StatusCreated, h.present(link, h.clock.Now()))
    }

    func (h *LinkHandler) writeServiceError(w http.ResponseWriter, r *http.Request, err error) {
        var ve *service.ValidationError
        var connErr *pgconn.ConnectError
        switch {
        case errors.As(err, &ve):
            h.metrics.CreateRejected(ve.Code)
            writeError(w, http.StatusUnprocessableEntity, ve.Code, ve.Message)
        case errors.As(err, &connErr), errors.Is(err, context.DeadlineExceeded):
            writeError(w, http.StatusServiceUnavailable, "service_unavailable", "tente de novo em instantes")
        default:
            slog.ErrorContext(r.Context(), "create link failed", "err", err)
            writeError(w, http.StatusInternalServerError, "internal_error", "erro interno")
        }
    }
    ```
  - `handler.LinkResponse` (mesmo formato da Story 5):
    ```go
    func (h *LinkHandler) present(l service.Link, now time.Time) LinkResponse {
        return LinkResponse{
            Code: l.Code, ShortURL: h.baseURL.JoinPath(l.Code).String(),
            OriginalURL: l.OriginalURL, CreatedAt: l.CreatedAt, ExpiresAt: l.ExpiresAt,
            ClickCount: l.ClickCount, LastClickedAt: l.LastClickedAt, Status: l.Status(now),
        }
    }
    ```
  - Router chi:
    ```go
    r.Group(func(r chi.Router) {
        r.Use(mw.ClientIP(cfg.TrustedProxyCIDRs), mw.Auth(apiKeys, authFailLimiter))
        // rate limit antes do decode: toda tentativa gasta cota, inclusive 400/413/422
        r.With(mw.RateLimit(limiter, ratelimit.ScopeCreate, mw.KeyByUserID)).
            Post("/links", linkHandler.Create)
        // GET/PATCH/DELETE/restore (Stories 5–7) ficam no grupo sem RateLimit
    })
    ```

- **Data/schema:**
  - Migration goose (cria `links` com todas as colunas canônicas do baseline, para as outras stories não precisarem de `ALTER`):
    ```sql
    -- +goose Up
    CREATE TABLE links (
        code            TEXT COLLATE "C" PRIMARY KEY CHECK (code ~ '^[0-9A-Za-z]{7}$'),
        owner_id        UUID NOT NULL REFERENCES users (id), -- mesmo tipo de users.id (Story 1)
        original_url    TEXT NOT NULL CHECK (octet_length(original_url) <= 2048),
        created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
        expires_at      TIMESTAMPTZ NOT NULL,
        deleted_at      TIMESTAMPTZ,
        deleted_by      TEXT CHECK (deleted_by IN ('owner', 'admin')),
        click_count     BIGINT NOT NULL DEFAULT 0,
        last_clicked_at TIMESTAMPTZ,
        CONSTRAINT links_expires_window
            CHECK (expires_at > created_at AND expires_at <= created_at + interval '720 hours'),
        CONSTRAINT links_deleted_pair CHECK ((deleted_at IS NULL) = (deleted_by IS NULL))
    );
    CREATE INDEX links_owner_created_at_idx ON links (owner_id, created_at DESC);

    -- +goose Down
    DROP TABLE links; -- só para dev: em produção os dados nunca são removidos
    ```
    - `code` é a PK com collation `"C"`: comparação binária e sensível a maiúsculas, como o base62 exige. A unicidade vale também para linhas deletadas, porque não há remoção física (AC10).
    - O teto usa `interval '720 hours'`, e não `'30 days'`, para bater exatamente com o `30*24h` do Go. Com `timestamptz`, `'30 days'` segue o fuso da sessão e pode variar 1h no horário de verão.
    - O `CHECK` do teto é defesa em profundidade: a regra vive na `ExpirationPolicy` e o banco barra qualquer caminho que a contorne, inclusive o update da Story 6.
    - O índice `(owner_id, created_at DESC)` serve a listagem da Story 5.
  - Query sqlc:
    ```sql
    -- name: InsertLink :one
    INSERT INTO links (code, owner_id, original_url, created_at, expires_at)
    VALUES (@code, @owner_id, @original_url, @created_at, @expires_at)
    ON CONFLICT (code) DO NOTHING
    RETURNING *;
    ```
    O `created_at` vem do `Clock` da aplicação e não do `DEFAULT now()`. Assim, o valor usado para validar o teto é o mesmo valor gravado.
  - Cache: a criação não escreve em `link:{code}`. O redirect (Story 3) popula a chave no primeiro miss (cache-aside).

- **Error handling:**
  - As regras de domínio devolvem `*ValidationError{Code, Message}`. O handler mapeia por `errors.As` para `422`, com o `code` da tabela acima. Nenhum desses caminhos gera code nem chega ao Postgres (AC4–AC7).
  - O formato de `expires_at` é checado no handler (`invalid_expires_at`), antes do service. Por isso o `ExpirationPolicy` só recebe `time.Time` válido.
  - Uma colisão é tratada dentro do service e nunca chega ao cliente. Só a 5ª colisão seguida vira `ErrCodeSpaceExhausted` → `500 internal_error`, com log de erro.
  - Postgres fora ou lento (`pgconn.ConnectError`, deadline do context) → `503 service_unavailable`. Qualquer outro erro → `500` com log. O erro bruto nunca vai para o corpo da resposta.
  - `401` e `429` saem dos middlewares (Story 1 e Story 9) antes do handler.

- **Dependencies/integration points:**
  - Story 1: tabela `users` e tipo de `users.id` (a migration de `links` roda depois da de `users`). O `AuthMiddleware` deixa o `user_id` no context e responde `401` para key ausente, inválida ou revogada.
  - Story 9: middleware `RateLimit` com escopo `create` (`rl:create:{user_id}`), montado antes do handler, e contagem de falhas em `rl:authfail:{ip}` no `AuthMiddleware`.
  - Story 3: lê as linhas de `links` e o cache `link:{code}`. Se a Story 3 adotar cache negativo para code inexistente, a criação passa a fazer `DEL link:{code}` depois do commit.
  - Story 5: compartilha o `LinkResponse` e o cálculo de `status`.
  - Story 6: reusa a `ExpirationPolicy` (com o `created_at` da linha) e herda o `CHECK links_expires_window`.

- **Non-functional requirements:**
  - Espaço de codes: 62^7 ≈ 3,5 × 10^12. Com 10 milhões de links, a chance de colisão por tentativa é de cerca de 3 × 10^-6, e 5 colisões seguidas é algo desprezível. O retry existe por correção, não por volume.
  - Custo por criação: validação em memória, 1 `EVALSHA` no Redis (rate limit) e 1 `INSERT` no Postgres. A criação não fica no caminho quente do redirect e não tem meta de latência própria.
  - Corpo limitado a 8 KiB (`MaxBytesReader`), para um cliente não conseguir prender memória com payload grande.
  - Concorrência: duas instâncias que geram o mesmo code ao mesmo tempo são resolvidas pela PK. Uma insere e a outra recebe 0 linhas e tenta de novo. Não precisa de lock.

- **Observability:**
  - Métricas Prometheus:
    - `shortener_links_created_total` (counter);
    - `shortener_link_create_rejected_total{reason}`, com `reason` = `error.code` de validação (conjunto fechado, cardinalidade baixa);
    - `shortener_link_code_collisions_total` (counter, esperado perto de zero).
    - A latência e os status de `POST /links` vêm do middleware HTTP comum.
  - Logs slog: `info` "link created" com `user_id`, `code`, `dest_host` e `expires_at`; `warn` a cada colisão; `error` para 5 colisões seguidas e erros de banco. Nunca loga a API key nem a `original_url` completa, porque a query string pode ter tokens. Só loga o host.
  - Alerta: qualquer `internal_error` em `POST /links`, ou `shortener_link_code_collisions_total` crescendo de forma contínua (sinal de gerador quebrado ou de RNG ruim).

- **Security/permissions:**
  - `POST /links` exige o `AuthMiddleware`. O `owner_id` vem só do context autenticado. Como o decode rejeita campos desconhecidos, o cliente não consegue injetar `owner_id`, `code` ou `click_count`.
  - O `401` é igual para key ausente, inválida e revogada, para não revelar quais keys existem. A tentativa conta em `rl:authfail:{ip}` contra força bruta.
  - Os codes vêm de `crypto/rand`, o que os torna imprevisíveis. Num espaço de 3,5 × 10^12, enumerar links por força bruta não compensa, e o redirect também tem rate limit por IP.
  - O serviço nunca acessa a `original_url`, então não há risco de SSRF. O uso como open redirect é um risco aceito pelo PRD (moderação reativa do admin).
  - A auto-referência compara o host normalizado com o de `PUBLIC_BASE_URL` e ignora o header `Host` da requisição. Isso impede links que apontam para o próprio shortener (loops de redirect).
