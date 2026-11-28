# User Story 6

- **Summary:** Dono ajusta a validade de um link ativo sem mudar o destino divulgado

## Use Case

- **As a** dono de links
- **I want to** estender ou encurtar o `expires_at` de um link ativo
- **so that** o link fique no ar pelo tempo certo, sem eu ter de criar outro e divulgar de novo

## Regras (PRD §5 Atualização)

- Só o `expires_at` pode mudar. O destino (`original_url`) é imutável.
- O novo `expires_at` tem de ser pelo menos 1 minuto no futuro e no máximo `created_at + 30 dias`. O teto conta como válido.
- Um link expirado não pode ser reativado.
- Um link deletado não aceita update.
- A mudança vale na hora para os visitantes (ver Story 3).

## Story Flow

```mermaid
flowchart TD
    A(["Dono: PATCH /links/{code}<br/>Authorization: Bearer key<br/>body com expires_at"]) --> B{"AuthMiddleware:<br/>key válida e dono não revogado?"}
    B -->|não| E401["401 unauthorized"]
    B -->|sim| C{"LinkHandler: body decodifica?<br/>JSON válido, sem campo desconhecido"}
    C -->|não| E400a["400 invalid_json"]
    C -->|sim| D{"body traz original_url?"}
    D -->|sim| E422a["422 original_url_immutable<br/>destino intacto"]
    D -->|não| P{"expires_at presente<br/>e em RFC 3339?"}
    P -->|não| E400b["400 expires_at_required / invalid_expires_at"]
    P -->|sim| F["LinkService.UpdateExpiresAt<br/>BEGIN + SELECT ... FOR UPDATE<br/>WHERE code e owner_id"]
    F --> G{"link encontrado<br/>para este dono?"}
    G -->|não| E404["404 link_not_found<br/>igual a inexistente"]
    G -->|sim| H{"status = deleted?"}
    H -->|sim| E409d["409 link_deleted<br/>restaure antes"]
    H -->|não| I{"status = expired?<br/>agora ≥ expires_at"}
    I -->|sim| E409e["409 link_expired<br/>não reativa"]
    I -->|não| J{"novo ≥ agora + 1 min?"}
    J -->|não| E422b["422 expires_too_soon"]
    J -->|sim| K{"novo ≤ created_at + 30 dias?"}
    K -->|não| E422c["422 expires_too_far"]
    K -->|sim| L["UPDATE links SET expires_at<br/>COMMIT"]
    L --> M["LinkCache.Invalidate<br/>DEL link:{code} + 2º DEL em ~1s"]
    M --> N(["200 com o link atualizado"])

    classDef ok fill:#90EE90,stroke:#333,stroke-width:2px,color:darkgreen
    classDef step fill:#87CEEB,stroke:#333,stroke-width:2px,color:darkblue
    classDef decision fill:#FFD700,stroke:#333,stroke-width:2px,color:black
    classDef error fill:#FFB6C1,stroke:#DC143C,stroke-width:2px,color:black
    class A,F,L,M step
    class B,C,D,P,G,H,I,J,K decision
    class N ok
    class E401,E400a,E400b,E422a,E404,E409d,E409e,E422b,E422c error
```

## Acceptance Criteria

### Cenário: estender expiração dentro do teto
- **Dado:** tenho um link ativo criado há 2 dias, que expira em 5 dias
- **Quando:** mudo o `expires_at` para `created_at + 30 dias`
- **Então:** o link passa a expirar nessa data

```mermaid
sequenceDiagram
    autonumber
    actor Dono
    participant MW as AuthMiddleware
    participant H as LinkHandler
    participant S as LinkService
    participant R as LinkRepository
    participant PG as Postgres
    participant C as LinkCache (Redis)

    Dono->>MW: PATCH /links/{code} com expires_at = created_at + 30d
    MW->>MW: valida Bearer key e põe owner_id no contexto
    MW->>H: UpdateLink(w, r)
    H->>H: decodifica body estrito e faz parse RFC 3339
    H->>S: UpdateExpiresAt(ctx, ownerID, code, novo)
    S->>R: UpdateExpiresAtForOwner(ctx, ownerID, code, decide)
    R->>PG: BEGIN e SELECT links WHERE code e owner_id FOR UPDATE
    PG-->>R: link ativo, created_at = hoje - 2d, expires_at = hoje + 5d
    R->>S: decide(link)
    S->>S: status active, novo ≥ agora + 1 min, novo ≤ created_at + 30d (teto inclusivo)
    S-->>R: novo expires_at aprovado
    R->>PG: UPDATE links SET expires_at = novo RETURNING e COMMIT
    PG-->>R: link atualizado
    R-->>S: Link
    S->>C: Invalidate(code)
    C-->>S: DEL link:{code} ok
    S-->>H: Link
    H-->>Dono: 200 com expires_at = created_at + 30d e status = active
```

### Cenário: encurtar expiração
- **Dado:** tenho um link ativo que expira em 7 dias
- **Quando:** mudo o `expires_at` para daqui a 1 hora
- **Então:** o link passa a expirar em 1 hora

```mermaid
sequenceDiagram
    autonumber
    actor Dono
    participant MW as AuthMiddleware
    participant H as LinkHandler
    participant S as LinkService
    participant R as LinkRepository
    participant PG as Postgres
    participant C as LinkCache (Redis)

    Dono->>MW: PATCH /links/{code} com expires_at = agora + 1h
    MW->>MW: valida Bearer key e põe owner_id no contexto
    MW->>H: UpdateLink(w, r)
    H->>H: decodifica body estrito e faz parse RFC 3339
    H->>S: UpdateExpiresAt(ctx, ownerID, code, agora + 1h)
    S->>R: UpdateExpiresAtForOwner(ctx, ownerID, code, decide)
    R->>PG: BEGIN e SELECT links WHERE code e owner_id FOR UPDATE
    PG-->>R: link ativo, expires_at = hoje + 7d
    R->>S: decide(link)
    S->>S: status active, agora + 1h ≥ agora + 1 min, agora + 1h ≤ created_at + 30d
    S-->>R: novo expires_at aprovado
    R->>PG: UPDATE links SET expires_at = agora + 1h RETURNING e COMMIT
    PG-->>R: link atualizado
    R-->>S: Link
    S->>C: Invalidate(code)
    C-->>S: DEL link:{code} ok
    Note over S,C: o próximo redirect em qualquer instância é cache miss e lê o novo expires_at do Postgres
    S-->>H: Link
    H-->>Dono: 200 com expires_at = agora + 1h e status = active
```

### Cenário: acima do teto a partir da criação
- **Dado:** tenho um link ativo criado há 10 dias
- **Quando:** mudo o `expires_at` para daqui a 25 dias (35 dias depois da criação)
- **Então:** a atualização é rejeitada com uma mensagem clara sobre o limite de 30 dias contados da criação

```mermaid
sequenceDiagram
    autonumber
    actor Dono
    participant MW as AuthMiddleware
    participant H as LinkHandler
    participant S as LinkService
    participant R as LinkRepository
    participant PG as Postgres

    Dono->>MW: PATCH /links/{code} com expires_at = agora + 25d
    MW->>MW: valida Bearer key e põe owner_id no contexto
    MW->>H: UpdateLink(w, r)
    H->>H: decodifica body estrito e faz parse RFC 3339
    H->>S: UpdateExpiresAt(ctx, ownerID, code, agora + 25d)
    S->>R: UpdateExpiresAtForOwner(ctx, ownerID, code, decide)
    R->>PG: BEGIN e SELECT links WHERE code e owner_id FOR UPDATE
    PG-->>R: link ativo, created_at = hoje - 10d
    R->>S: decide(link)
    S->>S: novo = created_at + 35d, maior que created_at + 30d
    S-->>R: ExpiresAtTooLateError com Max = created_at + 30d
    R->>PG: ROLLBACK
    R-->>S: ExpiresAtTooLateError
    S-->>H: ExpiresAtTooLateError
    H-->>Dono: 422 expires_too_far, mensagem cita o limite de 30 dias da criação e a data máxima
```

### Cenário: menos de 1 minuto no futuro
- **Dado:** tenho um link ativo
- **Quando:** mudo o `expires_at` para daqui a 30 segundos, ou para o passado
- **Então:** a atualização é rejeitada com uma mensagem clara sobre a vida mínima de 1 minuto

```mermaid
sequenceDiagram
    autonumber
    actor Dono
    participant MW as AuthMiddleware
    participant H as LinkHandler
    participant S as LinkService
    participant R as LinkRepository
    participant PG as Postgres

    Dono->>MW: PATCH /links/{code} com expires_at = agora + 30s (ou no passado)
    MW->>MW: valida Bearer key e põe owner_id no contexto
    MW->>H: UpdateLink(w, r)
    H->>H: decodifica body estrito e faz parse RFC 3339
    H->>S: UpdateExpiresAt(ctx, ownerID, code, novo)
    S->>R: UpdateExpiresAtForOwner(ctx, ownerID, code, decide)
    R->>PG: BEGIN e SELECT links WHERE code e owner_id FOR UPDATE
    PG-->>R: link ativo
    R->>S: decide(link)
    S->>S: novo menor que agora + 1 min
    S-->>R: ErrExpiresAtTooSoon
    R->>PG: ROLLBACK
    R-->>S: ErrExpiresAtTooSoon
    S-->>H: ErrExpiresAtTooSoon
    H-->>Dono: 422 expires_too_soon, mensagem sobre a vida mínima de 1 minuto
```

### Cenário: link expirado não reativa
- **Dado:** tenho um link expirado
- **Quando:** tento mudar o `expires_at` dele para uma data futura
- **Então:** a atualização é rejeitada, e o link continua expirado

```mermaid
sequenceDiagram
    autonumber
    actor Dono
    participant MW as AuthMiddleware
    participant H as LinkHandler
    participant S as LinkService
    participant R as LinkRepository
    participant PG as Postgres

    Dono->>MW: PATCH /links/{code} com expires_at no futuro
    MW->>MW: valida Bearer key e põe owner_id no contexto
    MW->>H: UpdateLink(w, r)
    H->>H: decodifica body estrito e faz parse RFC 3339
    H->>S: UpdateExpiresAt(ctx, ownerID, code, novo)
    S->>R: UpdateExpiresAtForOwner(ctx, ownerID, code, decide)
    R->>PG: BEGIN e SELECT links WHERE code e owner_id FOR UPDATE
    PG-->>R: link com deleted_at nulo e expires_at ≤ agora
    R->>S: decide(link)
    S->>S: Status(agora) = expired
    S-->>R: ErrLinkExpired
    R->>PG: ROLLBACK
    R-->>S: ErrLinkExpired
    S-->>H: ErrLinkExpired
    H-->>Dono: 409 link_expired, expires_at no banco continua o antigo
```

### Cenário: link deletado não aceita update
- **Dado:** tenho um link deletado
- **Quando:** tento mudar o `expires_at` dele
- **Então:** a atualização é rejeitada com uma mensagem dizendo que é preciso restaurar o link antes

```mermaid
sequenceDiagram
    autonumber
    actor Dono
    participant MW as AuthMiddleware
    participant H as LinkHandler
    participant S as LinkService
    participant R as LinkRepository
    participant PG as Postgres

    Dono->>MW: PATCH /links/{code} com expires_at válido
    MW->>MW: valida Bearer key e põe owner_id no contexto
    MW->>H: UpdateLink(w, r)
    H->>H: decodifica body estrito e faz parse RFC 3339
    H->>S: UpdateExpiresAt(ctx, ownerID, code, novo)
    S->>R: UpdateExpiresAtForOwner(ctx, ownerID, code, decide)
    R->>PG: BEGIN e SELECT links WHERE code e owner_id FOR UPDATE
    PG-->>R: link com deleted_at preenchido
    R->>S: decide(link)
    S->>S: Status(agora) = deleted (vence expired)
    S-->>R: ErrLinkDeleted
    R->>PG: ROLLBACK
    R-->>S: ErrLinkDeleted
    S-->>H: ErrLinkDeleted
    H-->>Dono: 409 link_deleted, mensagem pede para restaurar o link antes
```

### Cenário: destino não pode mudar
- **Dado:** tenho um link ativo
- **Quando:** tento mudar o `original_url`
- **Então:** a mudança é rejeitada, e o destino continua o mesmo

```mermaid
sequenceDiagram
    autonumber
    actor Dono
    participant MW as AuthMiddleware
    participant H as LinkHandler
    participant S as LinkService
    participant PG as Postgres

    Dono->>MW: PATCH /links/{code} com original_url no body
    MW->>MW: valida Bearer key e põe owner_id no contexto
    MW->>H: UpdateLink(w, r)
    H->>H: decodifica body estrito, campo original_url presente
    H-->>Dono: 422 original_url_immutable
    Note over H,PG: nenhuma chamada ao LinkService, ao Postgres ou ao Redis, o destino fica intacto
```

### Cenário: link de outro dono
- **Dado:** o link pertence a outro dono
- **Quando:** tento mudar o `expires_at` dele
- **Então:** a resposta é a mesma de um link que não existe

```mermaid
sequenceDiagram
    autonumber
    actor Dono
    participant MW as AuthMiddleware
    participant H as LinkHandler
    participant S as LinkService
    participant R as LinkRepository
    participant PG as Postgres

    Dono->>MW: PATCH /links/{code} de outro dono, com expires_at válido
    MW->>MW: valida Bearer key e põe owner_id no contexto
    MW->>H: UpdateLink(w, r)
    H->>H: decodifica body estrito e faz parse RFC 3339
    H->>S: UpdateExpiresAt(ctx, ownerID, code, novo)
    S->>R: UpdateExpiresAtForOwner(ctx, ownerID, code, decide)
    R->>PG: BEGIN e SELECT links WHERE code e owner_id FOR UPDATE
    PG-->>R: nenhuma linha (owner_id não casa)
    R->>PG: ROLLBACK
    R-->>S: ErrLinkNotFound
    S-->>H: ErrLinkNotFound
    H-->>Dono: 404 link_not_found, mesmo corpo de um code que não existe
```

## Implementation Details

- Classes/modules:
  - **`LinkHandler.UpdateLink`** (camada handler, novo método) — rota `PATCH /links/{code}`, atrás do `AuthMiddleware`. Faz a decodificação estrita do body, rejeita `original_url`, faz o parse de `expires_at` e mapeia erros do service para HTTP. Atende AC1–AC8; sozinho resolve AC7.
  - **`LinkService.UpdateExpiresAt`** (camada service, novo método) — dono das regras: status do link (deleted vence expired), vida mínima de 1 min e teto `created_at + 30d`. Atende AC1–AC6 e AC8.
  - **`ValidateExpiresAt`** (camada service, função compartilhada com a criação da Story 2) — uma regra única para criação e update. Se a Story 2 já a criou, este trabalho só a reusa; se não, nasce aqui. Atende AC1–AC4.
  - **`Link.Status(now)`** (camada service, compartilhado com a Story 5) — cálculo `active` | `expired` | `deleted`, com `deleted` vencendo `expired`. Atende AC5 e AC6.
  - **`LinkRepository.UpdateExpiresAtForOwner`** (camada repository, novo método) — abre a transação, trava a linha com `SELECT ... FOR UPDATE` filtrando por `code` e `owner_id`, chama o callback `decide` do service e grava. As regras ficam no service, e a atomicidade fica no repository. Atende AC1–AC6 e AC8.
  - **Queries sqlc novas** — `GetLinkForOwnerForUpdate` e `UpdateLinkExpiresAt`. Atendem AC1–AC6 e AC8.
  - **`LinkCache.Invalidate`** (camada cache, compartilhado com a Story 7) — `DEL link:{code}` depois do commit, com retry e um segundo `DEL` cerca de 1s depois (implementação única, ver technical-baseline). Atende AC1, AC2 e a regra "a mudança vale na hora".
  - **`Clock`** (interface do service) — `Now()` injetável, para testar as bordas de 1 min e 30 d sem `sleep`.
  - Direção das dependências: o service define os tipos de domínio (`Link`, erros) e as interfaces que consome (`LinkStore`, `LinkCacheInvalidator`, `Clock`). Repository e cache implementam essas interfaces, e a ligação é feita no `cmd/api` (e no `cmd/admin`). Assim o repository pode devolver os erros do service sem ciclo de import.

- Interface:
  ```go
  // service
  type LinkStore interface {
      UpdateExpiresAtForOwner(ctx context.Context, ownerID UserID, code string,
          decide func(cur Link) (time.Time, error)) (Link, error)
  }

  type LinkCacheInvalidator interface {
      Invalidate(ctx context.Context, code string) error
  }

  type Clock interface{ Now() time.Time }

  func (s *LinkService) UpdateExpiresAt(ctx context.Context, ownerID UserID, code string,
      newExpiresAt time.Time) (Link, error)

  func ValidateExpiresAt(createdAt, expiresAt, now time.Time) error

  // handler
  func (h *LinkHandler) UpdateLink(w http.ResponseWriter, r *http.Request)
  ```
  `UserID` é o tipo do `users.id` definido na Story 1.

- API contract:
  - `PATCH /links/{code}`
  - Headers: `Authorization: Bearer <key>`, `Content-Type: application/json`.
  - Request (só um campo aceito):
    ```json
    { "expires_at": "2026-12-20T15:04:05Z" }
    ```
    `expires_at` em RFC 3339, com fuso obrigatório. Frações de segundo são aceitas e truncadas para microssegundo (a precisão do `timestamptz`).
  - `200 OK`: a mesma representação do detalhe da Story 5.
    ```json
    {
      "code": "aB3dE9x",
      "short_url": "https://sho.rt/aB3dE9x",
      "original_url": "https://exemplo.com/pagina",
      "created_at": "2026-11-18T10:00:00.123456Z",
      "expires_at": "2026-12-18T10:00:00.123456Z",
      "click_count": 42,
      "last_clicked_at": "2026-11-20T09:12:00Z",
      "status": "active"
    }
    ```
  - Erros (formato do baseline `{"error": {"code", "message"}}`):

    | Status | `code` | Quando | AC |
    |---|---|---|---|
    | 400 | `invalid_json` | body não é JSON válido, está vazio, passa de 4 KiB ou traz campo fora de `expires_at` e `original_url` (mesmo código da story 2) | — |
    | 400 | `expires_at_required` | `expires_at` ausente ou `null` | — |
    | 400 | `invalid_expires_at` | `expires_at` fora de RFC 3339 | — |
    | 401 | (Story 1) | key ausente, inválida ou de dono revogado | — |
    | 404 | `link_not_found` | code inexistente ou de outro dono, com corpo idêntico | AC8 |
    | 409 | `link_deleted` | link com `deleted_at` preenchido (dono ou admin) | AC6 |
    | 409 | `link_expired` | `agora ≥ expires_at` | AC5 |
    | 422 | `original_url_immutable` | body traz `original_url` (com qualquer valor, inclusive `null`) | AC7 |
    | 422 | `expires_too_soon` | novo `< agora + 1 min` (inclui o passado) | AC4 |
    | 422 | `expires_too_far` | novo `> created_at + 30d` | AC3 |
    | 503 | `service_unavailable` | Postgres indisponível ou timeout | — |

  - Mensagens:
    - `link_not_found`: "Link não encontrado."
    - `link_deleted`: "O link está deletado. Restaure o link antes de alterar a expiração."
    - `link_expired`: "O link já expirou e não pode ser reativado."
    - `original_url_immutable`: "O destino do link não pode ser alterado. Só expires_at aceita mudança."
    - `expires_too_soon`: "expires_at tem de ser pelo menos 1 minuto no futuro."
    - `expires_too_far`: "expires_at não pode passar de 30 dias contados da criação do link (máximo: <created_at + 30d em RFC 3339>)."

- Code samples:
  ```go
  // service: regra de expiração, a mesma da criação (Story 2)
  const (
      MinLinkLifetime = time.Minute
      MaxLinkLifetime = 30 * 24 * time.Hour // 30 dias fixos de 24h, em UTC
  )

  var (
      ErrLinkNotFound     = errors.New("link not found")
      ErrLinkDeleted      = errors.New("link deleted")
      ErrLinkExpired      = errors.New("link expired")
      ErrExpiresAtTooSoon = errors.New("expires_at too soon")
      ErrExpiresAtTooLate = errors.New("expires_at too late")
  )

  type ExpiresAtTooLateError struct{ Max time.Time }

  func (e *ExpiresAtTooLateError) Error() string        { return ErrExpiresAtTooLate.Error() }
  func (e *ExpiresAtTooLateError) Is(target error) bool { return target == ErrExpiresAtTooLate }

  func ValidateExpiresAt(createdAt, expiresAt, now time.Time) error {
      if expiresAt.Before(now.Add(MinLinkLifetime)) {
          return ErrExpiresAtTooSoon
      }
      ceiling := createdAt.Add(MaxLinkLifetime)
      if expiresAt.After(ceiling) { // teto inclusivo: igual ao teto passa
          return &ExpiresAtTooLateError{Max: ceiling}
      }
      return nil
  }
  ```
  ```go
  // service: caso de uso
  func (s *LinkService) UpdateExpiresAt(ctx context.Context, ownerID UserID, code string,
      newExpiresAt time.Time) (Link, error) {
      newExpiresAt = newExpiresAt.UTC().Truncate(time.Microsecond)

      link, err := s.links.UpdateExpiresAtForOwner(ctx, ownerID, code, func(cur Link) (time.Time, error) {
          now := s.clock.Now()
          switch cur.Status(now) { // deleted vence expired
          case StatusDeleted:
              return time.Time{}, ErrLinkDeleted
          case StatusExpired:
              return time.Time{}, ErrLinkExpired
          }
          if err := ValidateExpiresAt(cur.CreatedAt, newExpiresAt, now); err != nil {
              return time.Time{}, err
          }
          return newExpiresAt, nil
      })
      if err != nil {
          return Link{}, err
      }

      // Só depois do commit. Uma falha aqui não desfaz o update (ver Error handling).
      if err := s.cache.Invalidate(ctx, code); err != nil {
          s.log.ErrorContext(ctx, "cache_invalidation_failed", "op", "update_expiry", "code", code, "err", err)
      }
      return link, nil
  }
  ```
  ```go
  // repository: transação + lock de linha; as regras vêm do callback do service
  func (r *LinkRepository) UpdateExpiresAtForOwner(ctx context.Context, ownerID service.UserID, code string,
      decide func(service.Link) (time.Time, error)) (service.Link, error) {
      var out service.Link
      err := pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
          q := r.q.WithTx(tx)
          row, err := q.GetLinkForOwnerForUpdate(ctx, GetLinkForOwnerForUpdateParams{Code: code, OwnerID: ownerID})
          if errors.Is(err, pgx.ErrNoRows) {
              return service.ErrLinkNotFound // outro dono e inexistente caem aqui
          }
          if err != nil {
              return err
          }
          newExpiresAt, err := decide(toLink(row))
          if err != nil {
              return err // BeginFunc faz ROLLBACK e devolve o erro do service sem mudança
          }
          updated, err := q.UpdateLinkExpiresAt(ctx, UpdateLinkExpiresAtParams{Code: code, ExpiresAt: newExpiresAt})
          if err != nil {
              return err
          }
          out = toLink(updated)
          return nil
      })
      return out, err
  }
  ```
  ```sql
  -- name: GetLinkForOwnerForUpdate :one
  SELECT * FROM links
  WHERE code = @code AND owner_id = @owner_id
  FOR UPDATE;

  -- name: UpdateLinkExpiresAt :one
  UPDATE links SET expires_at = @expires_at
  WHERE code = @code
  RETURNING *;
  ```
  ```go
  // handler: decodificação estrita; original_url é detectado como campo conhecido para dar 422 e não 400
  type updateLinkRequest struct {
      ExpiresAt   *string         `json:"expires_at"`
      OriginalURL json.RawMessage `json:"original_url"` // "null" também conta como presente
  }

  func (h *LinkHandler) UpdateLink(w http.ResponseWriter, r *http.Request) {
      ownerID := UserIDFromContext(r.Context()) // posto pelo AuthMiddleware (Story 1)
      code := chi.URLParam(r, "code")

      var req updateLinkRequest
      dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
      dec.DisallowUnknownFields()
      if err := dec.Decode(&req); err != nil {
          writeDecodeError(w, err) // 400 invalid_json (inclui campo desconhecido, como na story 2)
          return
      }
      if req.OriginalURL != nil {
          writeError(w, http.StatusUnprocessableEntity, "original_url_immutable",
              "O destino do link não pode ser alterado. Só expires_at aceita mudança.")
          return
      }
      if req.ExpiresAt == nil {
          writeError(w, http.StatusBadRequest, "expires_at_required", "expires_at é obrigatório.")
          return
      }
      expiresAt, err := time.Parse(time.RFC3339, *req.ExpiresAt)
      if err != nil {
          writeError(w, http.StatusBadRequest, "invalid_expires_at", "expires_at tem de estar em RFC 3339, com fuso.")
          return
      }

      link, err := h.links.UpdateExpiresAt(r.Context(), ownerID, code, expiresAt)
      if err != nil {
          writeLinkError(w, err) // tabela de mapeamento do API contract
          return
      }
      writeJSON(w, http.StatusOK, toLinkResponse(link, h.baseURL)) // mesmo presenter da Story 5
  }
  ```
  ```go
  // handler: mapeamento de erros do service, compartilhável com as Stories 5 e 7
  func writeLinkError(w http.ResponseWriter, err error) {
      var tooLate *service.ExpiresAtTooLateError
      switch {
      case errors.Is(err, service.ErrLinkNotFound):
          writeError(w, http.StatusNotFound, "link_not_found", "Link não encontrado.")
      case errors.Is(err, service.ErrLinkDeleted):
          writeError(w, http.StatusConflict, "link_deleted", "O link está deletado. Restaure o link antes de alterar a expiração.")
      case errors.Is(err, service.ErrLinkExpired):
          writeError(w, http.StatusConflict, "link_expired", "O link já expirou e não pode ser reativado.")
      case errors.Is(err, service.ErrExpiresAtTooSoon):
          writeError(w, http.StatusUnprocessableEntity, "expires_too_soon", "expires_at tem de ser pelo menos 1 minuto no futuro.")
      case errors.As(err, &tooLate):
          writeError(w, http.StatusUnprocessableEntity, "expires_too_far",
              fmt.Sprintf("expires_at não pode passar de 30 dias contados da criação do link (máximo: %s).",
                  tooLate.Max.Format(time.RFC3339Nano)))
      case isUnavailable(err): // pgconn errors de conexão, context.DeadlineExceeded
          writeError(w, http.StatusServiceUnavailable, "service_unavailable", "Serviço temporariamente indisponível.")
      default:
          writeError(w, http.StatusInternalServerError, "internal_error", "Erro interno.")
      }
  }
  ```
  ```go
  // LinkCache.Invalidate — implementação única, compartilhada pelas stories 6, 7 e 8 (ver technical-baseline)
  // 1) DEL imediato com retry curto (50, 100, 200 ms);
  // 2) segundo DEL depois de CACHE_INVALIDATE_SECOND_DEL_DELAY (padrão 1s) para fechar a corrida do cache-aside.
  func (c *LinkCache) Invalidate(ctx context.Context, code string) error {
      key := "link:" + code
      var err error
      for attempt, wait := 0, 50*time.Millisecond; attempt < 3; attempt, wait = attempt+1, wait*2 {
          if err = c.rdb.Del(ctx, key).Err(); err == nil {
              break
          }
          time.Sleep(wait)
      }
      c.pending.Add(1)
      time.AfterFunc(c.secondDelDelay, func() {
          defer c.pending.Done()
          _ = c.rdb.Del(context.Background(), key).Err()
      })
      return err
  }

  // Wait bloqueia até todos os segundos DEL agendados rodarem.
  // A API chama no graceful shutdown; o CLI admin chama antes de sair.
  func (c *LinkCache) Wait() { c.pending.Wait() }
  ```
  ```go
  // cmd/api: rota
  r.With(authMiddleware).Patch("/links/{code}", linkHandler.UpdateLink)
  ```

- Data/schema: nenhuma migration. Usa as colunas que o baseline já define em `links` (`code`, `owner_id`, `created_at`, `expires_at`, `deleted_at`). O lookup usa o índice único de `code` da Story 2. Também não muda o formato do valor em `link:{code}`, porque a invalidação só apaga a chave.

- Error handling:
  - Ordem das checagens: auth (401), depois body (400), `original_url` (422), formato de `expires_at` (400), existência e posse (404), `deleted` (409), `expired` (409), vida mínima (422) e teto (422). O estado vem antes do valor: um link deletado ou expirado com data inválida responde 409, e o dono vê primeiro o motivo que não some ao mudar a data.
  - Um body com `original_url` e `expires_at` juntos é rejeitado inteiro, sem aplicar nada (AC7).
  - Um link deletado pelo admin responde o mesmo `409 link_deleted` que um deletado pelo dono. A mensagem não indica moderação (PRD §5). A restauração em si segue as regras da Story 7.
  - Toda rejeição depois do lookup faz `ROLLBACK`, então o `expires_at` no banco não muda (AC3–AC6).
  - Update com o mesmo `expires_at` atual: aceito, `200`, idempotente (ainda faz o `DEL`).
  - Falha do `DEL` depois do commit: o Postgres é a fonte da verdade e o update já valeu, então a resposta é `200`. O erro vai para log e métrica. Isso só gera dado velho se o Redis falhar no `DEL` e ainda servir `GET`. Se o Redis está todo fora, o redirect já lê o Postgres (Story 3). O segundo `DEL` atrasado e o TTL da entrada de cache (Story 3) limitam essa janela.
  - Postgres fora ou timeout de contexto: `503 service_unavailable`, sem efeito parcial (a transação não comita).

- Dependencies/integration points:
  - Story 1: `AuthMiddleware`, `UserIDFromContext`, o tipo `UserID` e o bloqueio de dono revogado (401).
  - Story 2: a tabela `links`, `created_at` e a função `ValidateExpiresAt`, compartilhada.
  - Story 3: o cache-aside em `link:{code}` e o redirect, que compara `expires_at` com o relógio. Depois do `DEL`, o próximo redirect é cache miss e lê o valor novo.
  - Story 4: o flush do contador faz `UPDATE` na mesma linha. O `FOR UPDATE` serializa os dois por milissegundos, sem perder contagem.
  - Story 5: `Link.Status(now)`, o presenter `toLinkResponse` e o `404` igual para outro dono.
  - Story 7: delete e restore travam a mesma linha. Se o delete comita antes, o update vê `deleted` e responde 409; se comita depois, o delete vem por cima. `LinkCache.Invalidate` é compartilhado.

- Non-functional requirements:
  - Endpoint de baixo volume e sem rate limit (PRD §5). O lock de linha dura só a transação (um SELECT e um UPDATE), sem efeito no p99 do redirect, que não trava linhas.
  - Relógio único: o service usa `Clock.Now()` da aplicação (UTC), não o `now()` do Postgres. O redirect também usa o relógio da aplicação, então "expirado" quer dizer a mesma coisa nos dois caminhos. Os containers precisam de relógio sincronizado (o host do docker compose já garante).
  - Body limitado a 4 KiB, e o timeout da transação vem do contexto da requisição.
  - A comparação do teto usa `expires_at` truncado para microssegundo e `created_at` lido do banco, então `created_at + 30d`, ecoado pela API em RFC 3339 com frações, passa como igual (teto inclusivo).

- Observability:
  - Log INFO `link_expiry_updated` com `code`, `owner_id`, `old_expires_at`, `new_expires_at` e `request_id`.
  - Log ERROR `cache_invalidation_failed` com `op=update_expiry`, `code`, `attempts` e `err`.
  - Métrica `shortener_link_expiry_updates_total{result}`, com `result` ∈ `ok`, `not_found`, `deleted`, `expired`, `too_soon`, `too_late`, `original_url_immutable`, `invalid_request`, `unavailable`, `error`.
  - Métrica `shortener_cache_invalidation_errors_total{op="update_expiry"}`. Alerta: qualquer valor > 0 em 5 min, porque pode haver redirect com expiração velha.

- Security/permissions:
  - A rota exige `AuthMiddleware`. Dono revogado ou key inválida recebe 401 antes do handler, e a tentativa entra no `rl:authfail:{ip}` (Story 9).
  - A posse é checada no SQL (`WHERE code = @code AND owner_id = @owner_id`), não com um filtro depois da leitura. Outro dono e inexistente seguem o mesmo caminho e devolvem o mesmo corpo `404`, sem oráculo de existência.
  - O `422 original_url_immutable` sai antes de qualquer lookup, então também não revela se o code existe.
  - A imutabilidade do destino é garantida duas vezes: o handler rejeita o campo, e não existe query sqlc que faça `UPDATE` de `original_url`.
