# User Story 5

- **Summary:** Dono consulta os próprios links com status e métricas para acompanhar o que está no ar

## Use Case

- **As a** dono de links
- **I want to** listar meus links e ver o detalhe de cada um
- **so that** eu saiba o que está ativo, o que expirou ou foi deletado, e quanto cada link foi usado

## Story Flow

```mermaid
flowchart TD
    Start(["Dono chama a API com Authorization: Bearer key"]) --> Route{"Rota"}
    Route -->|"GET /links"| Auth["AuthMiddleware<br/>busca o hash da key"]
    Route -->|"GET /links/{code}"| Auth
    Auth --> AuthOK{"Key válida e dono não revogado?"}
    AuthOK -->|"Não"| E401["401 unauthorized"]
    AuthOK -->|"Sim"| Ctx["user_id no context"]
    Ctx --> Kind{"Listagem ou detalhe?"}

    Kind -->|"Listagem"| Parse["LinkHandler.List<br/>lê status, limit e cursor"]
    Parse --> ParseOK{"Parâmetros válidos?"}
    ParseOK -->|"Não"| E400["400 invalid_filter, invalid_limit ou invalid_cursor"]
    ParseOK -->|"Sim"| SvcList["LinkService.ListOwnerLinks"]
    SvcList --> Filter{"status=deleted?"}
    Filter -->|"Não"| QAlive["LinkRepository<br/>owner_id = user_id AND deleted_at IS NULL"]
    Filter -->|"Sim"| QDel["LinkRepository<br/>owner_id = user_id AND deleted_at IS NOT NULL"]

    Kind -->|"Detalhe"| CodeOK{"code tem formato válido?"}
    CodeOK -->|"Não"| E404["404 link_not_found"]
    CodeOK -->|"Sim"| SvcGet["LinkService.GetOwnerLink"]
    SvcGet --> QOne["LinkRepository<br/>code = code AND owner_id = user_id"]
    QOne --> Found{"Linha encontrada?"}
    Found -->|"Não: inexistente ou de outro dono"| E404

    QAlive -.-> PG[("Postgres: links")]
    QDel -.-> PG
    QOne -.-> PG

    QAlive --> Status["Link.Status(now) para cada link"]
    QDel --> Status
    Found -->|"Sim"| Status
    Status --> IsDel{"deleted_at preenchido?"}
    IsDel -->|"Sim"| SDel["deleted"]
    IsDel -->|"Não"| IsExp{"agora >= expires_at?"}
    IsExp -->|"Sim"| SExp["expired"]
    IsExp -->|"Não"| SAct["active"]
    SDel --> DTO["linkResponse<br/>short_url = PublicBaseURL + code<br/>sem deleted_at e sem deleted_by"]
    SExp --> DTO
    SAct --> DTO
    DTO --> Out{"Listagem ou detalhe?"}
    Out -->|"Listagem"| R200L["200 com links e next_cursor"]
    Out -->|"Detalhe"| R200D["200 com o link"]

    classDef decision fill:#FFD700,stroke:#333,stroke-width:2px,color:black
    classDef step fill:#87CEEB,stroke:#333,stroke-width:2px,color:darkblue
    classDef ok fill:#90EE90,stroke:#333,stroke-width:2px,color:darkgreen
    classDef error fill:#FFB6C1,stroke:#DC143C,stroke-width:2px,color:black
    classDef db fill:#E6E6FA,stroke:#333,stroke-width:2px,color:darkblue

    class Route,AuthOK,Kind,ParseOK,Filter,CodeOK,Found,IsDel,IsExp,Out decision
    class Start,Auth,Ctx,Parse,SvcList,QAlive,QDel,SvcGet,QOne,Status,SDel,SExp,SAct,DTO step
    class R200L,R200D ok
    class E401,E400,E404 error
    class PG db
```

## Regras (PRD §5 Consulta de links)

- Cada link traz estes campos: code, short_url, original_url, created_at, expires_at, click_count, last_clicked_at e status (`active`, `expired` ou `deleted`).
- No status calculado, `deleted` vence `expired`.
- Um link deletado pelo admin aparece como `deleted`, sem indicação de moderação.
- A listagem esconde os deletados por padrão. O filtro de deletados retorna só os deletados.
- O dono vê só os próprios links.

## Acceptance Criteria

### Cenário: listagem padrão esconde deletados
- **Dado:** tenho 2 links ativos, 1 expirado e 1 deletado
- **Quando:** listo meus links sem filtro
- **Então:** recebo os 3 links que não estão deletados, cada um com todos os campos e o status correto

```mermaid
sequenceDiagram
    autonumber
    actor Dono
    participant MW as AuthMiddleware
    participant H as LinkHandler
    participant S as LinkService
    participant R as LinkRepository
    participant PG as Postgres

    Dono->>MW: GET /links com Bearer key
    MW->>MW: valida o hash da key, user_id = U1
    MW->>H: request com user_id no context
    H->>H: parseListFilter: sem status, limit = 50, sem cursor
    H->>S: ListOwnerLinks(ctx, U1, ListFilter{OnlyDeleted: false, Limit: 50})
    S->>R: ListOwnerLinks(ctx, U1, false, after = nil, limit = 51)
    R->>PG: SELECT ... WHERE owner_id = U1 AND deleted_at IS NULL AND (created_at, code) menor que (infinity, vazio) ORDER BY created_at DESC, code DESC LIMIT 51
    PG-->>R: 3 linhas (2 ativas, 1 expirada), a deletada fica fora
    R-->>S: 3 Link
    S->>S: Link.Status(now) = active, active, expired
    S-->>H: LinkPage{Links: 3, Next: nil}
    H->>H: linkResponse com short_url = PublicBaseURL + code
    H-->>Dono: 200 {links: 3 itens com todos os campos e status, next_cursor: null}
```

### Cenário: filtro de deletados
- **Dado:** tenho 2 links ativos e 2 deletados
- **Quando:** listo meus links com o filtro de deletados
- **Então:** recebo só os 2 links deletados

```mermaid
sequenceDiagram
    autonumber
    actor Dono
    participant MW as AuthMiddleware
    participant H as LinkHandler
    participant S as LinkService
    participant R as LinkRepository
    participant PG as Postgres

    Dono->>MW: GET /links?status=deleted com Bearer key
    MW->>MW: valida o hash da key, user_id = U1
    MW->>H: request com user_id no context
    H->>H: parseListFilter: status = deleted, OnlyDeleted = true, limit = 50
    H->>S: ListOwnerLinks(ctx, U1, ListFilter{OnlyDeleted: true, Limit: 50})
    S->>R: ListOwnerLinks(ctx, U1, true, after = nil, limit = 51)
    R->>PG: SELECT ... WHERE owner_id = U1 AND deleted_at IS NOT NULL ORDER BY created_at DESC, code DESC LIMIT 51
    PG-->>R: 2 linhas deletadas, as 2 ativas ficam fora
    R-->>S: 2 Link
    S->>S: Link.Status(now) = deleted, deleted
    S-->>H: LinkPage{Links: 2, Next: nil}
    H-->>Dono: 200 {links: 2 itens com status deleted, next_cursor: null}
```

### Cenário: deletado e expirado mostra deleted
- **Dado:** tenho um link deletado cujo `expires_at` já passou
- **Quando:** consulto esse link
- **Então:** o status é `deleted`

```mermaid
sequenceDiagram
    autonumber
    actor Dono
    participant MW as AuthMiddleware
    participant H as LinkHandler
    participant S as LinkService
    participant R as LinkRepository
    participant PG as Postgres

    Dono->>MW: GET /links/aB3dE9x com Bearer key
    MW->>MW: valida o hash da key, user_id = U1
    MW->>H: request com user_id no context
    H->>H: IsValidCode(aB3dE9x) = true
    H->>S: GetOwnerLink(ctx, U1, aB3dE9x)
    S->>R: GetOwnerLink(ctx, U1, aB3dE9x)
    R->>PG: SELECT ... WHERE code = aB3dE9x AND owner_id = U1
    PG-->>R: 1 linha, deleted_at preenchido, expires_at no passado
    R-->>S: Link
    S->>S: Link.Status(now): deleted_at preenchido, deleted vence expired
    S-->>H: LinkView{Status: deleted}
    H-->>Dono: 200 {code: aB3dE9x, ..., status: deleted}
```

### Cenário: link moderado aparece como deleted
- **Dado:** o admin deletou um dos meus links
- **Quando:** consulto esse link
- **Então:** o status é `deleted`, igual a um link que eu mesmo deletei

```mermaid
sequenceDiagram
    autonumber
    actor Dono
    participant MW as AuthMiddleware
    participant H as LinkHandler
    participant S as LinkService
    participant R as LinkRepository
    participant PG as Postgres

    Dono->>MW: GET /links/mOd4567 com Bearer key
    MW->>MW: valida o hash da key, user_id = U1
    MW->>H: request com user_id no context
    H->>S: GetOwnerLink(ctx, U1, mOd4567)
    S->>R: GetOwnerLink(ctx, U1, mOd4567)
    R->>PG: SELECT ... WHERE code = mOd4567 AND owner_id = U1
    PG-->>R: 1 linha, deleted_at preenchido, deleted_by = admin
    R-->>S: Link com DeletedBy = admin
    S->>S: Link.Status(now) olha só deleted_at, ignora deleted_by, resultado deleted
    S-->>H: LinkView{Status: deleted}
    H->>H: linkResponse não tem deleted_at nem deleted_by
    H-->>Dono: 200 {code: mOd4567, ..., status: deleted}, mesmo corpo de um delete do dono
```

### Cenário: detalhe de um link
- **Dado:** tenho um link ativo com 5 cliques
- **Quando:** consulto o detalhe pelo code
- **Então:** recebo todos os campos, com `click_count = 5` e `status = active`

```mermaid
sequenceDiagram
    autonumber
    actor Dono
    participant MW as AuthMiddleware
    participant H as LinkHandler
    participant S as LinkService
    participant R as LinkRepository
    participant PG as Postgres

    Dono->>MW: GET /links/aB3dE9x com Bearer key
    MW->>MW: valida o hash da key, user_id = U1
    MW->>H: request com user_id no context
    H->>H: IsValidCode(aB3dE9x) = true
    H->>S: GetOwnerLink(ctx, U1, aB3dE9x)
    S->>R: GetOwnerLink(ctx, U1, aB3dE9x)
    R->>PG: SELECT ... WHERE code = aB3dE9x AND owner_id = U1
    PG-->>R: 1 linha, deleted_at nulo, expires_at no futuro, click_count = 5
    R-->>S: Link
    S->>S: Link.Status(now) = active
    S-->>H: LinkView{Status: active}
    H->>H: linkResponse com short_url = PublicBaseURL + code
    H-->>Dono: 200 {code, short_url, original_url, created_at, expires_at, click_count: 5, last_clicked_at, status: active}
```

### Cenário: link de outro dono não aparece
- **Dado:** outro dono tem o link `xYz1234`
- **Quando:** consulto o detalhe de `xYz1234` com a minha key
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

    Dono->>MW: GET /links/xYz1234 com Bearer key
    MW->>MW: valida o hash da key, user_id = U1
    MW->>H: request com user_id no context
    H->>H: IsValidCode(xYz1234) = true
    H->>S: GetOwnerLink(ctx, U1, xYz1234)
    S->>R: GetOwnerLink(ctx, U1, xYz1234)
    R->>PG: SELECT ... WHERE code = xYz1234 AND owner_id = U1
    PG-->>R: 0 linhas, o link é de U2
    R-->>S: ErrLinkNotFound (mapeado de pgx.ErrNoRows)
    S-->>H: ErrLinkNotFound
    H-->>Dono: 404 {error: {code: link_not_found, message: link não encontrado}}
    Note over Dono,PG: mesmo status, mesmo corpo e mesma query de um code que não existe
```

### Cenário: lista só com meus links
- **Dado:** outros donos têm links
- **Quando:** listo meus links
- **Então:** nenhum link de outro dono aparece

```mermaid
sequenceDiagram
    autonumber
    actor Dono
    participant MW as AuthMiddleware
    participant H as LinkHandler
    participant S as LinkService
    participant R as LinkRepository
    participant PG as Postgres

    Dono->>MW: GET /links com Bearer key
    MW->>MW: valida o hash da key, user_id = U1
    MW->>H: request com user_id no context
    H->>S: ListOwnerLinks(ctx, U1, ListFilter{OnlyDeleted: false, Limit: 50})
    S->>R: ListOwnerLinks(ctx, U1, false, after = nil, limit = 51)
    R->>PG: SELECT ... WHERE owner_id = U1 AND deleted_at IS NULL ORDER BY created_at DESC, code DESC LIMIT 51
    Note over PG: links de U2 e U3 existem, mas não casam owner_id = U1
    PG-->>R: só linhas com owner_id = U1
    R-->>S: Links de U1
    S->>S: Link.Status(now) para cada link
    S-->>H: LinkPage só com links de U1
    H-->>Dono: 200 {links: só links de U1, next_cursor}
```

## Implementation Details

Feature nova: não existe fluxo de consulta hoje, por isso não há AS IS. As duas rotas leem direto do Postgres. O cache `link:{code}` é só do redirect (Story 3), então a consulta do dono nunca mostra um status antigo de delete ou de expiração.

Pendências técnicas resolvidas nesta story:

- **Status para link de outro dono:** `404 link_not_found`, com o mesmo corpo de um code inexistente, como manda o technical baseline. A query filtra por `code` e `owner_id` juntos, então os dois casos fazem o mesmo caminho e o mesmo trabalho. Não existe ramo separado que diga que "o link existe, mas não é seu".
- **Paginação da listagem:** keyset (cursor) ordenada por `(created_at DESC, code DESC)`. `limit` vale 50 por padrão e vai de 1 a 100. O cursor é opaco e vem em `next_cursor`. A escolha é keyset e não offset por três motivos. Os dados nunca são apagados (não há purge), então o custo da página precisa ser O(limit) em qualquer profundidade. Links são criados durante a navegação, e offset pularia ou repetiria itens. E o índice `(owner_id, created_at, code)` atende a query direto.

- **Classes/modules:**
  - `service.Link`, `service.LinkStatus` e `Link.Status(now)` (novo, em `internal/service`). São a entidade de domínio e o cálculo do status: `deleted` vence `expired`, e `expired` vale quando `agora >= expires_at`. O cálculo olha só `deleted_at` e nunca `deleted_by`. Atende AC1 a AC5. Se a Story 2 já tiver criado `Link`, esta story só adiciona `Status`. O redirect da Story 3 pode reusar `Link.Status` para a parte deletado/expirado e somar a regra do dono revogado por cima.
  - `service.LinkService` (estende o serviço criado pela Story 2) com dois métodos novos, `ListOwnerLinks` e `GetOwnerLink`. Calcula o status com um relógio injetado (`now func() time.Time`) para os testes serem determinísticos. Atende todos os ACs.
  - `service.ListFilter`, `service.Cursor`, `service.LinkView` e `service.LinkPage` (novos): filtro, posição da página e resultado com o status já calculado. Atendem AC1, AC2 e AC7.
  - `service.LinkStore` (interface do lado do consumidor, em `internal/service`). É estendida com `ListOwnerLinks` e `GetOwnerLink`. `ErrLinkNotFound` e `ErrInvalidCursor` são erros sentinela do service. Atende AC6.
  - `repository.LinkRepo` (wrapper do sqlc em `internal/repository`) com as queries `ListOwnerLinks` e `GetOwnerLink`. Converte `pgx.ErrNoRows` em `service.ErrLinkNotFound` e as linhas do sqlc em `service.Link`. O repository importa o service, e o contrário nunca acontece. Atende todos os ACs.
  - `handler.LinkHandler` (estende o handler da Story 2) com `List` e `Get`, mais `parseListFilter` e o DTO `linkResponse`, que não tem `deleted_at` nem `deleted_by`. Atende todos os ACs, e AC4 em especial.
  - Router `chi` em `cmd/api`: `GET /links` e `GET /links/{code}` ficam no grupo autenticado, junto com as outras rotas do dono. Esse grupo usa o `AuthMiddleware` da Story 1 e o limite `rl:authfail:{ip}` da Story 9. Rotas estáticas têm prioridade sobre `/{code}` no chi, e `links` tem 5 caracteres, então não colide com um code de 7.
  - Migration `goose` nova: índice de listagem por dono (ver Data/schema). Atende AC1, AC2 e AC7.

- **Interface:**
  ```go
  // internal/service
  type LinkStatus string

  const (
      StatusActive  LinkStatus = "active"
      StatusExpired LinkStatus = "expired"
      StatusDeleted LinkStatus = "deleted"
  )

  func (l Link) Status(now time.Time) LinkStatus

  type ListFilter struct {
      OnlyDeleted bool    // ?status=deleted
      Limit       int     // 1..100, padrão 50
      After       *Cursor // nil = primeira página
  }

  type Cursor struct {
      CreatedAt time.Time
      Code      string
  }

  type LinkView struct {
      Link
      Status LinkStatus
  }

  type LinkPage struct {
      Links []LinkView
      Next  *Cursor // nil = última página
  }

  type LinkStore interface {
      // ... métodos das outras stories
      ListOwnerLinks(ctx context.Context, ownerID UserID, onlyDeleted bool, after *Cursor, limit int) ([]Link, error)
      GetOwnerLink(ctx context.Context, ownerID UserID, code string) (Link, error)
  }

  func (s *LinkService) ListOwnerLinks(ctx context.Context, ownerID UserID, f ListFilter) (LinkPage, error)
  func (s *LinkService) GetOwnerLink(ctx context.Context, ownerID UserID, code string) (LinkView, error)

  func (c Cursor) Encode() string
  func DecodeCursor(s string) (*Cursor, error) // ErrInvalidCursor

  var (
      ErrLinkNotFound  = errors.New("link not found")
      ErrInvalidCursor = errors.New("invalid cursor")
  )

  // internal/handler
  func (h *LinkHandler) List(w http.ResponseWriter, r *http.Request)
  func (h *LinkHandler) Get(w http.ResponseWriter, r *http.Request)
  ```
  `UserID` é o tipo do ID de usuário definido na Story 1. `IsValidCode` (7 caracteres base62) vem da Story 2.

- **API contract:**
  - `GET /links`
    - Header: `Authorization: Bearer <key>`.
    - Query: `status` (opcional, só aceita `deleted`), `limit` (opcional, inteiro de 1 a 100, padrão 50), `cursor` (opcional, valor opaco de um `next_cursor` anterior).
    - `200 OK`:
      ```json
      {
        "links": [
          {
            "code": "aB3dE9x",
            "short_url": "https://sho.rt/aB3dE9x",
            "original_url": "https://exemplo.com/pagina",
            "created_at": "2026-11-20T12:00:00Z",
            "expires_at": "2026-11-27T12:00:00Z",
            "click_count": 5,
            "last_clicked_at": "2026-11-20T13:10:00Z",
            "status": "active"
          }
        ],
        "next_cursor": "MTc2MzY0MDAwMDAwMDAwMC5hQjNkRTl4"
      }
      ```
      `links` é sempre um array, que fica `[]` quando não há links. `next_cursor` é `null` na última página. `last_clicked_at` é `null` se o link nunca foi clicado. Os timestamps saem em RFC 3339, em UTC.
    - `400 Bad Request`: `invalid_filter` (`status` diferente de `deleted`), `invalid_limit` (não é inteiro ou está fora de 1 a 100), `invalid_cursor` (cursor ilegível).
  - `GET /links/{code}`
    - Header: `Authorization: Bearer <key>`.
    - `200 OK`: o mesmo objeto de link da listagem, sem envelope. Devolve links em qualquer status, inclusive `deleted` (AC3 e AC4).
    - `404 Not Found`: `{"error": {"code": "link_not_found", "message": "link não encontrado"}}`. É a resposta para code inexistente, code de outro dono e code com formato inválido (AC6).
  - Nas duas rotas:
    - `401 unauthorized` quando a key falta, é inválida ou é de um dono revogado (Story 1).
    - `429` com `Retry-After` quando o IP passa do limite de tentativas de auth inválida (Story 9).
    - `503 service_unavailable` quando o Postgres está fora.
    - `500 internal_error` para qualquer outra falha.
  - Não há rate limit para chamadas autenticadas nessas rotas (PRD §5).

- **Code samples:**
  ```go
  // service.Link: status calculado (AC1 a AC5)
  func (l Link) Status(now time.Time) LinkStatus {
      if l.DeletedAt != nil { // deleted vence expired; deleted_by (owner|admin) não importa aqui
          return StatusDeleted
      }
      if !now.Before(l.ExpiresAt) { // agora >= expires_at
          return StatusExpired
      }
      return StatusActive
  }
  ```
  ```go
  // service.LinkService: listagem paginada (AC1, AC2, AC7)
  func (s *LinkService) ListOwnerLinks(ctx context.Context, ownerID UserID, f ListFilter) (LinkPage, error) {
      rows, err := s.store.ListOwnerLinks(ctx, ownerID, f.OnlyDeleted, f.After, f.Limit+1) // +1 diz se há próxima página
      if err != nil {
          return LinkPage{}, fmt.Errorf("list owner links: %w", err)
      }
      page := LinkPage{Links: make([]LinkView, 0, min(len(rows), f.Limit))}
      if len(rows) > f.Limit {
          rows = rows[:f.Limit]
          last := rows[len(rows)-1]
          page.Next = &Cursor{CreatedAt: last.CreatedAt, Code: last.Code}
      }
      now := s.now()
      for _, l := range rows {
          page.Links = append(page.Links, LinkView{Link: l, Status: l.Status(now)})
      }
      return page, nil
  }

  // detalhe (AC3 a AC6): inexistente e de outro dono chegam iguais, como ErrLinkNotFound
  func (s *LinkService) GetOwnerLink(ctx context.Context, ownerID UserID, code string) (LinkView, error) {
      l, err := s.store.GetOwnerLink(ctx, ownerID, code)
      if err != nil {
          return LinkView{}, err
      }
      return LinkView{Link: l, Status: l.Status(s.now())}, nil
  }
  ```
  ```go
  // service.Cursor: cursor opaco "<unix_micro>.<code>" em base64url
  func (c Cursor) Encode() string {
      raw := strconv.FormatInt(c.CreatedAt.UnixMicro(), 10) + "." + c.Code // micro = precisão do timestamptz
      return base64.RawURLEncoding.EncodeToString([]byte(raw))
  }

  func DecodeCursor(s string) (*Cursor, error) {
      raw, err := base64.RawURLEncoding.DecodeString(s)
      if err != nil {
          return nil, ErrInvalidCursor
      }
      ts, code, ok := strings.Cut(string(raw), ".")
      micros, perr := strconv.ParseInt(ts, 10, 64)
      if !ok || perr != nil || !IsValidCode(code) {
          return nil, ErrInvalidCursor
      }
      return &Cursor{CreatedAt: time.UnixMicro(micros).UTC(), Code: code}, nil
  }
  ```
  ```sql
  -- queries sqlc da tabela links

  -- name: ListOwnerLinks :many
  SELECT code, owner_id, original_url, created_at, expires_at,
         deleted_at, deleted_by, click_count, last_clicked_at
  FROM links
  WHERE owner_id = @owner_id
    AND (deleted_at IS NOT NULL) = @only_deleted::bool
    AND (created_at, code) < (@after_created_at::timestamptz, @after_code::text)
  ORDER BY created_at DESC, code DESC
  LIMIT @lim;

  -- name: GetOwnerLink :one
  SELECT code, owner_id, original_url, created_at, expires_at,
         deleted_at, deleted_by, click_count, last_clicked_at
  FROM links
  WHERE code = @code AND owner_id = @owner_id;
  ```
  ```go
  // repository.LinkRepo: wrapper do sqlc
  func (r *LinkRepo) ListOwnerLinks(ctx context.Context, ownerID service.UserID, onlyDeleted bool, after *service.Cursor, limit int) ([]service.Link, error) {
      // primeira página: ('infinity', '') fica acima de qualquer linha, sem OR que impeça o range scan no índice
      afterTS := pgtype.Timestamptz{InfinityModifier: pgtype.Infinity, Valid: true}
      afterCode := ""
      if after != nil {
          afterTS = pgtype.Timestamptz{Time: after.CreatedAt, Valid: true}
          afterCode = after.Code
      }
      rows, err := r.q.ListOwnerLinks(ctx, sqlc.ListOwnerLinksParams{
          OwnerID: ownerID, OnlyDeleted: onlyDeleted,
          AfterCreatedAt: afterTS, AfterCode: afterCode, Lim: int32(limit),
      })
      if err != nil {
          return nil, fmt.Errorf("query ListOwnerLinks: %w", err)
      }
      out := make([]service.Link, 0, len(rows))
      for _, row := range rows {
          out = append(out, toLink(row))
      }
      return out, nil
  }

  func (r *LinkRepo) GetOwnerLink(ctx context.Context, ownerID service.UserID, code string) (service.Link, error) {
      row, err := r.q.GetOwnerLink(ctx, sqlc.GetOwnerLinkParams{Code: code, OwnerID: ownerID})
      if errors.Is(err, pgx.ErrNoRows) {
          return service.Link{}, service.ErrLinkNotFound // inexistente ou de outro dono: indistinguíveis
      }
      if err != nil {
          return service.Link{}, fmt.Errorf("query GetOwnerLink: %w", err)
      }
      return toLink(row), nil
  }
  ```
  ```go
  // handler.LinkHandler
  const (
      defaultListLimit = 50
      maxListLimit     = 100
  )

  type linkResponse struct {
      Code          string             `json:"code"`
      ShortURL      string             `json:"short_url"`
      OriginalURL   string             `json:"original_url"`
      CreatedAt     time.Time          `json:"created_at"`
      ExpiresAt     time.Time          `json:"expires_at"`
      ClickCount    int64              `json:"click_count"`
      LastClickedAt *time.Time         `json:"last_clicked_at"`
      Status        service.LinkStatus `json:"status"`
      // sem DeletedAt e DeletedBy: o dono não vê indicação de moderação (AC4)
  }

  type listResponse struct {
      Links      []linkResponse `json:"links"`
      NextCursor *string        `json:"next_cursor"`
  }

  func (h *LinkHandler) List(w http.ResponseWriter, r *http.Request) {
      f, apiErr := parseListFilter(r.URL.Query())
      if apiErr != nil {
          writeError(w, http.StatusBadRequest, apiErr.Code, apiErr.Message)
          return
      }
      page, err := h.links.ListOwnerLinks(r.Context(), UserIDFrom(r.Context()), f) // owner só vem do context
      if err != nil {
          h.writeServiceError(w, r, err)
          return
      }
      resp := listResponse{Links: make([]linkResponse, 0, len(page.Links))} // [] e não null
      for _, v := range page.Links {
          resp.Links = append(resp.Links, h.toResponse(v))
      }
      if page.Next != nil {
          c := page.Next.Encode()
          resp.NextCursor = &c
      }
      writeJSON(w, http.StatusOK, resp)
  }

  func parseListFilter(q url.Values) (service.ListFilter, *apiError) {
      f := service.ListFilter{Limit: defaultListLimit}
      switch q.Get("status") {
      case "":
      case "deleted":
          f.OnlyDeleted = true
      default:
          return f, &apiError{Code: "invalid_filter", Message: "status aceita só o valor deleted"}
      }
      if v := q.Get("limit"); v != "" {
          n, err := strconv.Atoi(v)
          if err != nil || n < 1 || n > maxListLimit {
              return f, &apiError{Code: "invalid_limit", Message: "limit deve ser um inteiro entre 1 e 100"}
          }
          f.Limit = n
      }
      if v := q.Get("cursor"); v != "" {
          c, err := service.DecodeCursor(v)
          if err != nil {
              return f, &apiError{Code: "invalid_cursor", Message: "cursor inválido"}
          }
          f.After = c
      }
      return f, nil
  }

  func (h *LinkHandler) Get(w http.ResponseWriter, r *http.Request) {
      code := chi.URLParam(r, "code")
      if !service.IsValidCode(code) { // formato inválido: mesma resposta de inexistente, sem ir ao banco
          writeError(w, http.StatusNotFound, "link_not_found", "link não encontrado")
          return
      }
      v, err := h.links.GetOwnerLink(r.Context(), UserIDFrom(r.Context()), code)
      if err != nil {
          h.writeServiceError(w, r, err)
          return
      }
      writeJSON(w, http.StatusOK, h.toResponse(v))
  }

  func (h *LinkHandler) toResponse(v service.LinkView) linkResponse {
      return linkResponse{
          Code:          v.Code,
          ShortURL:      strings.TrimRight(h.cfg.PublicBaseURL, "/") + "/" + v.Code,
          OriginalURL:   v.OriginalURL,
          CreatedAt:     v.CreatedAt.UTC(),
          ExpiresAt:     v.ExpiresAt.UTC(),
          ClickCount:    v.ClickCount,
          LastClickedAt: v.LastClickedAt,
          Status:        v.Status,
      }
  }

  func (h *LinkHandler) writeServiceError(w http.ResponseWriter, r *http.Request, err error) {
      switch {
      case errors.Is(err, service.ErrLinkNotFound):
          writeError(w, http.StatusNotFound, "link_not_found", "link não encontrado")
      case isDBUnavailable(err): // pgconn.ConnectError, context.DeadlineExceeded, pool esgotado
          h.log.WarnContext(r.Context(), "postgres unavailable", "route", chi.RouteContext(r.Context()).RoutePattern(), "err", err)
          writeError(w, http.StatusServiceUnavailable, "service_unavailable", "serviço temporariamente indisponível")
      default:
          h.log.ErrorContext(r.Context(), "owner link query failed", "err", err)
          writeError(w, http.StatusInternalServerError, "internal_error", "erro interno")
      }
  }
  ```
  ```go
  // router da API: rotas no grupo autenticado
  r.Group(func(r chi.Router) {
      r.Use(authFailRateLimit, authMiddleware) // Story 9 e Story 1
      r.Get("/links", linkHandler.List)
      r.Get("/links/{code}", linkHandler.Get)
      // POST /links (Story 2), PATCH/DELETE/restore (Stories 6 e 7) ficam no mesmo grupo
  })
  ```

- **Data/schema:**
  - Nenhuma coluna nova. A story lê `code`, `owner_id`, `original_url`, `created_at`, `expires_at`, `deleted_at`, `deleted_by`, `click_count` e `last_clicked_at`, que já estão na tabela `links` do baseline. Lê `deleted_by` só para o mapeamento interno, e esse campo nunca vai na resposta.
  - Migration `goose` nova, `add_links_owner_listing_index`:
    ```sql
    -- +goose Up
    CREATE INDEX IF NOT EXISTS links_owner_created_code_idx
        ON links (owner_id, created_at DESC, code DESC);
    -- +goose Down
    DROP INDEX IF EXISTS links_owner_created_code_idx;
    ```
    Esse índice atende a listagem com e sem o filtro de deletados (o `deleted_at` é um filtro residual) e a listagem por usuário do CLI admin (Story 8). O detalhe usa o índice único de `code` que a Story 2 já cria.
  - `timestamptz` vem do sqlc como `pgtype.Timestamptz` (pgx v5). O wrapper converte para `time.Time` e `*time.Time` (`deleted_at`, `last_clicked_at`) dentro de `toLink`.

- **Error handling:**
  - `ErrLinkNotFound` vira `404 link_not_found`, para code inexistente, code de outro dono e code com formato inválido (AC6). Status e corpo são idênticos nos três casos.
  - Um filtro inválido vira `400` com `invalid_filter`, `invalid_limit` ou `invalid_cursor`, antes de qualquer acesso ao banco.
  - Postgres fora (falha de conexão, timeout do context, pool esgotado) vira `503 service_unavailable`. Essas rotas não têm fallback em cache, porque o cache só tem dados do redirect e não tem `click_count`.
  - Qualquer outra falha do repository vira `500 internal_error`, com log `error`.
  - Key ausente, inválida ou revogada vira `401` no `AuthMiddleware` (Story 1), e a request não chega ao handler.
  - Listagem sem resultado é `200` com `links: []`, e não `404`.

- **Dependencies/integration points:**
  - Story 1: `AuthMiddleware`, `UserIDFrom(ctx)` e o tipo `UserID`. Um dono revogado recebe `401`.
  - Story 2: a tabela `links`, o índice único de `code`, `LinkService`, `LinkHandler`, `IsValidCode` e `Config.PublicBaseURL`. É a mesma base pública que a Story 2 usa para detectar auto-referência. Esta story só monta `short_url` a partir dela.
  - Story 4: grava `click_count` e `last_clicked_at`. A consulta pode mostrar até 1 minuto de atraso, como o PRD permite.
  - Stories 7 e 8: gravam `deleted_at` e `deleted_by`. O AC1 da Story 7 usa `GET /links?status=deleted`. A Story 8 pode reusar o índice de listagem.
  - Story 9: `rl:authfail:{ip}` vale para essas rotas. Não há limite para chamadas autenticadas.
  - Story 3: pode reusar `Link.Status(now)` para a parte deletado/expirado do redirect.

- **Non-functional requirements:**
  - Os dados crescem sem limite (não há purge). A keyset pagination mantém o custo de cada página em O(limit) com range scan no índice, em qualquer profundidade.
  - O teto de 100 itens por página limita o tamanho da resposta e o tempo da query.
  - A query usa o context da request, com o timeout do servidor HTTP. Não segura conexão do pool além disso.
  - A consulta lê sempre o Postgres. Delete, restore e mudança de `expires_at` aparecem na hora, sem depender da invalidação do cache.
  - O status é calculado com o relógio da instância. A diferença de relógio entre instâncias, dentro do docker compose, é desprezível perto da granularidade de 1 minuto das regras de expiração.

- **Observability:**
  - O middleware HTTP compartilhado conta `shortener_http_requests_total{route,method,status}` e mede `shortener_http_request_duration_seconds{route,method}`. O label `route` usa o pattern do chi (`/links`, `/links/{code}`) e nunca o path cru, para não explodir a cardinalidade.
  - Log `slog` por request com `user_id`, `route`, `status` e `result_count` (na listagem). Não loga `original_url` nem a key.
  - Log `warn` quando o Postgres está fora (`503`) e `error` para falha inesperada (`500`).

- **Security/permissions:**
  - O `owner_id` vem só do context autenticado, nunca da query string nem do path. Toda query tem `owner_id = @owner_id` (AC6 e AC7).
  - O cursor só carrega a posição (`created_at` e `code`). Um cursor forjado não muda o dono da query, então não vaza links de outro dono.
  - `404` para link de outro dono, com o mesmo corpo e a mesma query de um inexistente, impede descobrir codes de outros donos.
  - `deleted_by` e `deleted_at` nunca vão para o DTO, então o dono não vê indicação de moderação (AC4).
  - Chamadas com key inválida passam pelo limite `rl:authfail:{ip}` (Story 9), que protege contra brute-force de key.
