# User Story 8

- **Summary:** Admin modera links abusivos sem perder dados e sem que o dono desfaça a moderação

## Use Case

- **As a** operador (admin)
- **I want to** encontrar os links de um usuário e deletar ou restaurar links pelo CLI admin
- **so that** eu tire do ar destinos abusivos na hora, e corrija moderações feitas por engano

## Regras (PRD §5 CLI admin — Moderação)

- O admin lista os links de um usuário pelo ID gerado e busca um link pelo code.
- O delete do admin vale também para um link que o dono já tinha deletado. Nesse caso, o delete passa a ser do admin.
- O dono não restaura um link deletado pelo admin.
- O admin restaura um link deletado pelo admin. Se o link já passou do `expires_at`, ele volta como expirado.
- Tudo vale na hora para os visitantes.

## Story Flow

```mermaid
flowchart TD
    Start(["👤 Admin roda o CLI admin"]) --> Cmd{"Qual comando?"}

    Cmd -->|"links list --user ID"| LU["🔍 UserService: busca usuário pelo ID"]
    LU --> LUok{"Usuário existe?"}
    LUok -->|"Não"| ErrUser["❌ user_not_found, exit 3"]
    LUok -->|"Sim"| LL["💾 ListLinksByOwner: todos os links, inclusive deletados"]
    LL --> LOut["📋 Tabela: code, original_url, expires_at, status, deleted_by"]

    Cmd -->|"links get CODE"| GC["💾 GetLinkWithOwnerByCode"]
    GC --> GCok{"Link existe?"}
    GCok -->|"Não"| ErrCode["❌ link_not_found, exit 3"]
    GCok -->|"Sim"| GOut["📋 Link, owner_id e status"]

    Cmd -->|"links delete CODE"| DL["💾 UPDATE: deleted_by = admin, deleted_at = COALESCE(deleted_at, now())"]
    DL --> DLok{"Link existe?"}
    DLok -->|"Não"| ErrCode
    DLok -->|"Sim"| DInv["⚡ Commit, depois DEL link:{code} no Redis"]
    DInv --> DOut["✅ Link deletado pelo admin. Redirect responde 404"]

    Cmd -->|"links restore CODE"| RL["💾 UPDATE: deleted_at = NULL, deleted_by = NULL, só se deleted_by = admin"]
    RL --> RLok{"Linha atualizada?"}
    RLok -->|"Não: link não existe"| ErrCode
    RLok -->|"Não: link não está deletado"| ErrNotDel["❌ link_not_deleted, exit 4"]
    RLok -->|"Não: delete é do dono"| ErrOwner["❌ link_deleted_by_owner, exit 4"]
    RLok -->|"Sim"| RInv["⚡ Commit, depois DEL link:{code} no Redis"]
    RInv --> RExp{"agora menor que expires_at?"}
    RExp -->|"Sim"| RAct["✅ Status active. Redirect responde 302"]
    RExp -->|"Não"| RExpd["⏰ Status expired. Redirect responde 410"]

    classDef action fill:#87CEEB,stroke:#333,stroke-width:2px,color:darkblue
    classDef decision fill:#FFD700,stroke:#333,stroke-width:2px,color:black
    classDef ok fill:#90EE90,stroke:#333,stroke-width:2px,color:darkgreen
    classDef error fill:#FFB6C1,stroke:#DC143C,stroke-width:2px,color:black

    class LU,LL,GC,DL,DInv,RL,RInv action
    class Cmd,LUok,GCok,DLok,RLok,RExp decision
    class Start,LOut,GOut,DOut,RAct,RExpd ok
    class ErrUser,ErrCode,ErrNotDel,ErrOwner error
```

## Acceptance Criteria

### Cenário: listar links de um usuário
- **Dado:** o usuário com ID `u-123` tem 3 links, um deles deletado
- **Quando:** listo os links de `u-123` no CLI
- **Então:** vejo os 3 links e o status de cada um

```mermaid
sequenceDiagram
    autonumber
    actor Admin as 👤 Admin
    participant CLI as ⚙️ CLI admin
    participant US as UserService
    participant LS as LinkService
    participant DB as 💾 Postgres

    Admin->>CLI: links list --user u-123
    CLI->>US: GetByID(ctx, "u-123")
    US->>DB: SELECT id, status FROM users WHERE id = 'u-123'
    DB-->>US: 1 linha (status active)
    US-->>CLI: User u-123
    CLI->>LS: AdminListByOwner(ctx, "u-123", page)
    LS->>DB: ListLinksByOwner, sem filtro de deleted_at, ORDER BY created_at DESC
    DB-->>LS: 3 linhas, uma com deleted_at preenchido
    LS->>LS: Status(now) de cada link, deleted vence expired
    LS-->>CLI: 3 AdminLinkView com status e deleted_by
    CLI-->>Admin: tabela com 3 linhas (2 active ou expired, 1 deleted), exit 0
```

### Cenário: buscar link por code
- **Dado:** existe o link `aB3dE9x`
- **Quando:** busco `aB3dE9x` no CLI
- **Então:** vejo o link, o dono (ID) e o status

```mermaid
sequenceDiagram
    autonumber
    actor Admin as 👤 Admin
    participant CLI as ⚙️ CLI admin
    participant LS as LinkService
    participant DB as 💾 Postgres

    Admin->>CLI: links get aB3dE9x
    CLI->>LS: AdminGetByCode(ctx, "aB3dE9x")
    LS->>DB: GetLinkWithOwnerByCode, links JOIN users ON owner_id
    DB-->>LS: 1 linha (link + users.status do dono)
    LS->>LS: Status(now) calculado
    LS-->>CLI: AdminLinkView (code, original_url, owner_id, owner_status, status, deleted_by)
    CLI-->>Admin: detalhe do link com owner_id e status, exit 0
```

### Cenário: deletar link por moderação
- **Dado:** um link ativo de um usuário
- **Quando:** deleto o link pelo CLI
- **Então:** visitantes passam a receber `404` na hora

```mermaid
sequenceDiagram
    autonumber
    actor Admin as 👤 Admin
    participant CLI as ⚙️ CLI admin
    participant LS as LinkService
    participant DB as 💾 Postgres
    participant RC as ⚡ Redis
    actor Vis as 👤 Visitante
    participant API as 🌐 API (redirect)

    Admin->>CLI: links delete aB3dE9x
    CLI->>LS: AdminDelete(ctx, "aB3dE9x")
    LS->>DB: AdminDeleteLink: SET deleted_by = admin, deleted_at = COALESCE(deleted_at, now())
    DB-->>LS: 1 linha, prev_deleted_by = NULL (commit)
    LS->>RC: DEL link:aB3dE9x
    RC-->>LS: 1
    LS-->>CLI: AdminDeleteResult (status deleted, deleted_by admin, took_over false)
    CLI-->>Admin: "link aB3dE9x deletado por moderação", exit 0
    Vis->>API: GET /aB3dE9x
    API->>RC: MGET link:aB3dE9x user:{owner_id}:status
    RC-->>API: link:aB3dE9x ausente (miss)
    API->>DB: GetLinkByCode("aB3dE9x")
    DB-->>API: link com deleted_at preenchido
    API-->>Vis: 404 com corpo curto de erro (contrato da story 3)
```

### Cenário: assumir delete feito pelo dono
- **Dado:** o dono já deletou um link
- **Quando:** deleto esse link pelo CLI
- **Então:** o link passa a ser deletado pelo admin, e o dono não consegue mais restaurá-lo

```mermaid
sequenceDiagram
    autonumber
    actor Admin as 👤 Admin
    participant CLI as ⚙️ CLI admin
    participant LS as LinkService
    participant DB as 💾 Postgres
    participant RC as ⚡ Redis
    actor Dono as 👤 Dono
    participant API as 🌐 API do dono

    Note over DB: link aB3dE9x com deleted_by = owner
    Admin->>CLI: links delete aB3dE9x
    CLI->>LS: AdminDelete(ctx, "aB3dE9x")
    LS->>DB: AdminDeleteLink: SET deleted_by = admin, deleted_at preservado pelo COALESCE
    DB-->>LS: 1 linha, prev_deleted_by = owner (commit)
    LS->>RC: DEL link:aB3dE9x
    RC-->>LS: 0 ou 1
    LS-->>CLI: AdminDeleteResult (deleted_by admin, took_over true)
    CLI-->>Admin: "link aB3dE9x: delete do dono assumido pelo admin", exit 0
    Dono->>API: restaurar aB3dE9x (endpoint da story 7)
    API->>LS: Restore(ctx, ownerID, "aB3dE9x")
    LS->>DB: UPDATE ... WHERE code = aB3dE9x AND owner_id = dono AND deleted_by = owner
    DB-->>LS: 0 linhas, leitura de classificação mostra deleted_by = admin
    LS-->>API: ErrDeletedByAdmin
    API-->>Dono: erro de restauração rejeitada (contrato da story 7), link continua deletado
```

### Cenário: restaurar link moderado
- **Dado:** deletei por moderação um link cujo `expires_at` ainda está no futuro
- **Quando:** restauro o link pelo CLI
- **Então:** o link volta a `active`, e os visitantes recebem `302`

```mermaid
sequenceDiagram
    autonumber
    actor Admin as 👤 Admin
    participant CLI as ⚙️ CLI admin
    participant LS as LinkService
    participant DB as 💾 Postgres
    participant RC as ⚡ Redis
    actor Vis as 👤 Visitante
    participant API as 🌐 API (redirect)

    Note over DB: link aB3dE9x com deleted_by = admin e expires_at no futuro
    Admin->>CLI: links restore aB3dE9x
    CLI->>LS: AdminRestore(ctx, "aB3dE9x")
    LS->>DB: AdminRestoreLink: SET deleted_at = NULL, deleted_by = NULL WHERE deleted_by = admin
    DB-->>LS: 1 linha (commit)
    LS->>RC: DEL link:aB3dE9x
    RC-->>LS: 0 ou 1
    LS->>LS: Status(now) = active, pois now menor que expires_at
    LS-->>CLI: AdminLinkView (status active)
    CLI-->>Admin: "link aB3dE9x restaurado, status active", exit 0
    Vis->>API: GET /aB3dE9x
    API->>RC: MGET link:aB3dE9x user:{owner_id}:status
    RC-->>API: link:aB3dE9x ausente (miss)
    API->>DB: GetLinkByCode("aB3dE9x")
    DB-->>API: link sem deleted_at, expires_at no futuro
    API->>RC: SET link:aB3dE9x (cache-aside)
    API-->>Vis: 302 Location original_url
```

### Cenário: restaurar link moderado já expirado
- **Dado:** deletei por moderação um link cujo `expires_at` já passou
- **Quando:** restauro o link pelo CLI
- **Então:** o link volta como `expired`, e os visitantes recebem `410`

```mermaid
sequenceDiagram
    autonumber
    actor Admin as 👤 Admin
    participant CLI as ⚙️ CLI admin
    participant LS as LinkService
    participant DB as 💾 Postgres
    participant RC as ⚡ Redis
    actor Vis as 👤 Visitante
    participant API as 🌐 API (redirect)

    Note over DB: link aB3dE9x com deleted_by = admin e expires_at no passado
    Admin->>CLI: links restore aB3dE9x
    CLI->>LS: AdminRestore(ctx, "aB3dE9x")
    LS->>DB: AdminRestoreLink: SET deleted_at = NULL, deleted_by = NULL WHERE deleted_by = admin
    DB-->>LS: 1 linha (commit), expires_at não muda
    LS->>RC: DEL link:aB3dE9x
    RC-->>LS: 0 ou 1
    LS->>LS: Status(now) = expired, pois now maior ou igual a expires_at
    LS-->>CLI: AdminLinkView (status expired)
    CLI-->>Admin: "link aB3dE9x restaurado, status expired", exit 0
    Vis->>API: GET /aB3dE9x
    API->>RC: MGET link:aB3dE9x user:{owner_id}:status
    RC-->>API: link:aB3dE9x ausente (miss)
    API->>DB: GetLinkByCode("aB3dE9x")
    DB-->>API: link sem deleted_at, expires_at no passado
    API-->>Vis: 410 com corpo curto de erro (contrato da story 3)
```

## Implementation Details

Feature nova: não existe código hoje (repositório só com docs). A story segue o baseline técnico: o CLI admin (`cmd/admin`) fala direto com Postgres e Redis e reusa a camada de service. Não há endpoint HTTP de admin.

- Classes/modules:
  - **Comandos `links` do CLI admin** (novo): quatro subcomandos, `list`, `get`, `delete`, `restore`. Só fazem parse de argumentos, chamam o `LinkService` e formatam a saída e o exit code. A biblioteca de subcomandos e o esqueleto do binário vêm da story 1, que cria o CLI. Serve AC1 a AC6.
  - **`LinkService`** (estende): quatro métodos novos de admin, `AdminListByOwner`, `AdminGetByCode`, `AdminDelete`, `AdminRestore`. Reusa o cálculo de status `Link.Status(now)` (`deleted` vence `expired`) já usado pelo redirect e pela listagem do dono. Serve AC1 a AC6.
  - **`AdminLinkView`** (novo tipo de service): visão do link para o admin. Mostra `owner_id`, `owner_status` e `deleted_by`, que a API do dono não expõe. Serve AC1 e AC2, e é o retorno de delete e restore.
  - **Repository de links** (estende): queries sqlc novas, `ListLinksByOwnerForAdmin`, `CountLinksByOwner`, `GetLinkWithOwnerByCode`, `AdminDeleteLink`, `AdminRestoreLink`. Reusa `GetLinkByCode`. Serve AC1 a AC6.
  - **Repository de usuários** (reusa, story 1): `GetUserByID`, para separar "usuário inexistente" de "usuário sem links". Serve AC1.
  - **`LinkCache`** (reusa ou cria, cache-aside dos links): `Invalidate(ctx, code)` = `DEL link:{code}` com retry curto e um segundo `DEL` cerca de 1s depois; o CLI chama `LinkCache.Wait()` antes de sair (implementação única, ver technical-baseline). É o mesmo método que delete, restore e update de `expires_at` do dono usam. Serve AC3 a AC6.

- Interface:
  ```go
  // LinkService — métodos de admin (sem checagem de dono)
  func (s *LinkService) AdminListByOwner(ctx context.Context, ownerID string, page Page) (AdminLinkPage, error)
  func (s *LinkService) AdminGetByCode(ctx context.Context, code string) (AdminLinkView, error)
  func (s *LinkService) AdminDelete(ctx context.Context, code string) (AdminDeleteResult, error)
  func (s *LinkService) AdminRestore(ctx context.Context, code string) (AdminLinkView, error)

  type Page struct{ Limit, Offset int32 }

  type AdminLinkPage struct {
      Owner AdminOwner      // ID + status (active | revoked)
      Links []AdminLinkView
      Total int64
  }

  type AdminLinkView struct {
      Code          string
      OwnerID       string
      OwnerStatus   UserStatus  // active | revoked
      OriginalURL   string
      CreatedAt     time.Time
      ExpiresAt     time.Time
      DeletedAt     *time.Time
      DeletedBy     *DeletedBy  // nil | owner | admin
      ClickCount    int64
      LastClickedAt *time.Time
      Status        LinkStatus  // active | expired | deleted, calculado com s.now()
  }

  type AdminDeleteResult struct {
      Link          AdminLinkView
      PrevDeletedBy *DeletedBy // nil = estava no ar, owner = assumiu o delete, admin = no-op
  }

  // LinkCache
  func (c *LinkCache) Invalidate(ctx context.Context, code string) error

  // Erros do service (sentinelas, comparados com errors.Is)
  var (
      ErrUserNotFound       = errors.New("user not found")
      ErrLinkNotFound       = errors.New("link not found")      // compartilhado com a story 7
      ErrLinkNotDeleted     = errors.New("link not deleted")    // compartilhado com a story 7
      ErrLinkDeletedByOwner = errors.New("link deleted by owner")
      ErrCacheInvalidation  = errors.New("cache invalidation failed")
  )
  ```

- API contract (CLI, sem HTTP):

  | Comando | Argumentos e flags | Saída de sucesso (stdout) | Exit |
  |---|---|---|---|
  | `admin links list --user <id>` | `--limit` (padrão 100, máx. 1000), `--offset` (padrão 0), `--json` | Cabeçalho `usuário <id> (status: <active\|revoked>), <total> links`, depois uma tabela `CODE  STATUS  DELETED_BY  EXPIRES_AT  CLICKS  ORIGINAL_URL` com **todos** os links, inclusive deletados, em `created_at DESC`. Rodapé `mostrando <a>-<b> de <total>`. Usuário sem links mostra o cabeçalho com `0 links`. | 0 |
  | `admin links get <code>` | `--json` | Linhas `chave: valor` com `code`, `owner_id`, `owner_status`, `status`, `deleted_by`, `original_url`, `created_at`, `expires_at`, `deleted_at`, `click_count`, `last_clicked_at` | 0 |
  | `admin links delete <code>` | `--json` | `link <code> deletado por moderação` (estava no ar), `link <code>: delete do dono assumido pelo admin` (era `owner`) ou `link <code> já estava deletado pelo admin` (no-op) | 0 |
  | `admin links restore <code>` | `--json` | `link <code> restaurado, status <active\|expired>` | 0 |

  Com `--json`, o sucesso imprime o `AdminLinkView` (ou `AdminLinkPage`) em snake_case. Os erros vão para stderr. Em texto o formato é `erro [<code>]: <mensagem>`. Com `--json`, o erro sai no mesmo formato da API: `{"error": {"code": "<snake_case>", "message": "<texto>"}}`.

  Respostas de erro (resolve o 🔧 da story). Exit codes são os mesmos do binário inteiro (story 1): `0` sucesso, `1` infra ou erro inesperado, `2` uso inválido, `3` não encontrado, `4` recusado pelo estado atual, `5` banco alterado mas cache não.

  | Caso | `code` | Mensagem | Exit |
  |---|---|---|---|
  | ID de usuário inexistente (inclusive formato inválido) | `user_not_found` | `usuário "<id>" não existe` | 3 |
  | Code inexistente (inclusive formato inválido) | `link_not_found` | `link "<code>" não existe` | 3 |
  | Restaurar link que não está deletado | `link_not_deleted` | `link "<code>" não está deletado (status atual: <active\|expired>)` | 4 |
  | Restaurar link deletado pelo dono | `link_deleted_by_owner` | `link "<code>" foi deletado pelo dono; só o dono pode restaurar. Para moderar, use "links delete"` | 4 |
  | Argumento ausente ou flag inválida (`--limit` fora de 1..1000) | `invalid_argument` | uso do comando | 2 |
  | Postgres indisponível | `database_unavailable` | `não foi possível falar com o Postgres; nada foi alterado` | 1 |
  | Escrita gravada, mas o `DEL link:{code}` falhou depois do retry | `cache_invalidation_failed` | `mudança gravada no Postgres, mas o cache de "<code>" não foi limpo; rode o mesmo comando de novo` | 5 |

  O delete de um link já deletado pelo admin **não é erro**: é no-op, exit 0, e o `deleted_at` original fica como está. A moderação é idempotente, e o admin pode repetir o comando sem medo.

- Code samples:
  ```go
  // LinkService.AdminListByOwner — AC1
  func (s *LinkService) AdminListByOwner(ctx context.Context, ownerID string, p Page) (AdminLinkPage, error) {
      owner, err := s.users.GetUserByID(ctx, ownerID)
      if errors.Is(err, repository.ErrNotFound) {
          return AdminLinkPage{}, ErrUserNotFound // separa "não existe" de "existe sem links"
      }
      if err != nil {
          return AdminLinkPage{}, fmt.Errorf("get user %s: %w", ownerID, err)
      }
      rows, err := s.links.ListLinksByOwnerForAdmin(ctx, ownerID, p.Limit, p.Offset) // sem filtro de deleted_at
      if err != nil {
          return AdminLinkPage{}, fmt.Errorf("list links of %s: %w", ownerID, err)
      }
      total, err := s.links.CountLinksByOwner(ctx, ownerID)
      if err != nil {
          return AdminLinkPage{}, fmt.Errorf("count links of %s: %w", ownerID, err)
      }
      now := s.now()
      views := make([]AdminLinkView, 0, len(rows))
      for _, r := range rows {
          views = append(views, toAdminView(r, owner.Status, now))
      }
      return AdminLinkPage{Owner: AdminOwner{ID: owner.ID, Status: owner.Status}, Links: views, Total: total}, nil
  }
  ```
  ```go
  // LinkService.AdminGetByCode — AC2
  func (s *LinkService) AdminGetByCode(ctx context.Context, code string) (AdminLinkView, error) {
      row, err := s.links.GetLinkWithOwnerByCode(ctx, code) // JOIN users: traz o status do dono
      if errors.Is(err, repository.ErrNotFound) {
          return AdminLinkView{}, ErrLinkNotFound
      }
      if err != nil {
          return AdminLinkView{}, fmt.Errorf("get link %s: %w", code, err)
      }
      return toAdminView(row.Link, row.OwnerStatus, s.now()), nil
  }
  ```
  ```go
  // LinkService.AdminDelete — AC3, AC4
  func (s *LinkService) AdminDelete(ctx context.Context, code string) (AdminDeleteResult, error) {
      row, err := s.links.AdminDeleteLink(ctx, code) // um UPDATE atômico, ver Data/schema
      if errors.Is(err, repository.ErrNotFound) {
          return AdminDeleteResult{}, ErrLinkNotFound
      }
      if err != nil {
          return AdminDeleteResult{}, fmt.Errorf("admin delete %s: %w", code, err)
      }
      res := AdminDeleteResult{
          Link:          toAdminView(row.Link, row.OwnerStatus, s.now()),
          PrevDeletedBy: row.PrevDeletedBy,
      }
      // Invalida também no no-op: repetir o comando conserta um DEL que falhou antes.
      if err := s.cache.Invalidate(ctx, code); err != nil {
          return res, fmt.Errorf("%w: %v", ErrCacheInvalidation, err)
      }
      s.log.InfoContext(ctx, "admin_moderation",
          "action", "delete", "code", code, "owner_id", row.Link.OwnerID,
          "prev_deleted_by", deref(row.PrevDeletedBy), "result", deleteOutcome(row.PrevDeletedBy))
      return res, nil
  }
  ```
  ```go
  // LinkService.AdminRestore — AC5, AC6 e erros de restore
  func (s *LinkService) AdminRestore(ctx context.Context, code string) (AdminLinkView, error) {
      row, err := s.links.AdminRestoreLink(ctx, code) // só casa com deleted_by = 'admin'
      if errors.Is(err, repository.ErrNotFound) {
          return AdminLinkView{}, s.classifyRestoreMiss(ctx, code)
      }
      if err != nil {
          return AdminLinkView{}, fmt.Errorf("admin restore %s: %w", code, err)
      }
      view := toAdminView(row.Link, row.OwnerStatus, s.now()) // active ou expired; expires_at não muda
      if err := s.cache.Invalidate(ctx, code); err != nil {
          return view, fmt.Errorf("%w: %v", ErrCacheInvalidation, err)
      }
      s.log.InfoContext(ctx, "admin_moderation",
          "action", "restore", "code", code, "owner_id", view.OwnerID, "result", string(view.Status))
      return view, nil
  }

  // Zero linhas no UPDATE: descobre por quê.
  func (s *LinkService) classifyRestoreMiss(ctx context.Context, code string) error {
      l, err := s.links.GetLinkByCode(ctx, code)
      if errors.Is(err, repository.ErrNotFound) {
          return ErrLinkNotFound
      }
      if err != nil {
          return fmt.Errorf("get link %s: %w", code, err)
      }
      _ = s.cache.Invalidate(ctx, code) // best effort: conserta um DEL de uma execução anterior
      if l.DeletedBy == nil {
          return fmt.Errorf("%w (status atual: %s)", ErrLinkNotDeleted, l.Status(s.now()))
      }
      return ErrLinkDeletedByOwner // o único valor que sobra é owner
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
  // CLI admin — mapeamento de erro para code + exit (comum aos 4 subcomandos)
  func errorFor(err error) (code string, exit int) {
      switch {
      case errors.Is(err, service.ErrUserNotFound):
          return "user_not_found", 3
      case errors.Is(err, service.ErrLinkNotFound):
          return "link_not_found", 3
      case errors.Is(err, service.ErrLinkNotDeleted):
          return "link_not_deleted", 4
      case errors.Is(err, service.ErrLinkDeletedByOwner):
          return "link_deleted_by_owner", 4
      case errors.Is(err, service.ErrCacheInvalidation):
          return "cache_invalidation_failed", 5
      default:
          return "database_unavailable", 1
      }
  }

  func runLinksRestore(ctx context.Context, svc *service.LinkService, o Output, code string) int {
      view, err := svc.AdminRestore(ctx, code)
      if err != nil {
          return o.Error(errorFor(err))
      }
      return o.Success(view, fmt.Sprintf("link %s restaurado, status %s", view.Code, view.Status))
  }
  ```

- Data/schema:
  - Sem coluna nova. A story usa as colunas de `links` do baseline: `deleted_at` e `deleted_by` (`owner` | `admin`).
  - Constraints que a moderação exige. A migration goose base de `links` deve ter as duas; se não tiver, esta story adiciona uma migration:
    ```sql
    ALTER TABLE links
      ADD CONSTRAINT links_deleted_by_chk CHECK (deleted_by IN ('owner', 'admin')),
      ADD CONSTRAINT links_deleted_pair_chk CHECK ((deleted_at IS NULL) = (deleted_by IS NULL));
    ```
  - Índice `links (owner_id, created_at DESC)` para `links list --user`. É o mesmo índice da listagem do dono (story 5). Não criar um segundo.
  - Queries sqlc:
    ```sql
    -- name: ListLinksByOwnerForAdmin :many
    SELECT * FROM links
    WHERE owner_id = $1
    ORDER BY created_at DESC, code
    LIMIT $2 OFFSET $3;

    -- name: CountLinksByOwner :one
    SELECT count(*) FROM links WHERE owner_id = $1;

    -- name: GetLinkWithOwnerByCode :one
    SELECT sqlc.embed(l), u.status AS owner_status
    FROM links l JOIN users u ON u.id = l.owner_id
    WHERE l.code = $1;

    -- name: AdminDeleteLink :one
    -- O CTE trava a linha e guarda o deleted_by anterior. O COALESCE preserva o deleted_at
    -- quando o admin assume o delete do dono, ou quando o link já estava deletado pelo admin (no-op).
    WITH prev AS (
      SELECT code, deleted_by AS prev_deleted_by
      FROM links WHERE code = $1
      FOR UPDATE
    )
    UPDATE links l
    SET deleted_by = 'admin',
        deleted_at = COALESCE(l.deleted_at, now())
    FROM prev, users u
    WHERE l.code = prev.code AND u.id = l.owner_id
    RETURNING sqlc.embed(l), prev.prev_deleted_by, <status do dono> AS owner_status;

    -- name: AdminRestoreLink :one
    UPDATE links l
    SET deleted_at = NULL, deleted_by = NULL
    FROM users u
    WHERE l.code = $1 AND l.deleted_by = 'admin' AND u.id = l.owner_id
    RETURNING sqlc.embed(l), <status do dono> AS owner_status;
    ```
  - `owner_status` vem de `users.status` (`active` | `revoked`), definido na story 1. É a mesma expressão nas três queries, com `JOIN users u ON u.id = l.owner_id`.
  - `expires_at`, `click_count` e `last_clicked_at` não mudam no delete nem no restore. O restore de link já expirado volta como `expired` porque o status é calculado, e não gravado.

- Error handling:
  - Todo erro sai pelas sentinelas do service. O CLI traduz cada uma para `code` + mensagem + exit pela tabela acima. A causa de infraestrutura vai no log, não no stdout.
  - A ordem é sempre commit no Postgres e depois `DEL link:{code}` (baseline). Se o Postgres falha, nada muda e o cache não é tocado (exit 1, `database_unavailable`).
  - Se o `DEL` falha depois de 3 tentativas (50, 100 e 200 ms), a mudança já está gravada. O CLI avisa com `cache_invalidation_failed` (exit 5) e pede para repetir o comando. Repetir é seguro: o delete é idempotente, e o restore repetido cai em `link_not_deleted`, mas antes limpa o cache em `classifyRestoreMiss`.
  - Restore com zero linhas: uma leitura extra classifica o motivo (`link_not_found`, `link_not_deleted` ou `link_deleted_by_owner`). Essa leitura só roda no caminho de erro.

- Dependencies/integration points:
  - **Story 1:** binário `cmd/admin`, biblioteca de subcomandos, leitura de config (DSN do Postgres e endereço do Redis), `GetUserByID` e a coluna que diz se o usuário está revogado (alimenta `owner_status`).
  - **Story 2:** migration base de `links` com `deleted_at`, `deleted_by` e as constraints acima.
  - **Story 3:** o redirect relê o Postgres em cache miss e aplica `404` > `410` > `302`. É isso que faz AC3, AC5 e AC6 valerem "na hora" depois do `DEL`. Os corpos de `404` e `410` são definidos lá.
  - **Story 5:** `Link.Status(now)` e o índice `(owner_id, created_at DESC)`. A API do dono não pode expor `deleted_by`: um link moderado aparece só como `deleted`.
  - **Story 7:** o restore do dono **precisa** filtrar `AND deleted_by = 'owner'` no próprio `UPDATE`, e não só num `SELECT` antes. É essa condição que garante AC4 com corrida entre o dono e o admin. As sentinelas `ErrLinkNotFound` e `ErrLinkNotDeleted` são compartilhadas.

- Non-functional requirements:
  - **Concorrência dono x admin (AC4):** o `FOR UPDATE` do `AdminDeleteLink` serializa com o restore do dono. Se o dono restaura primeiro, o admin vê o link no ar e faz um delete normal. Se o admin deleta primeiro, o `UPDATE` do dono casa zero linhas e é rejeitado. Nos dois casos o estado final é `deleted_by = admin`.
  - **Volume:** a listagem paginada (`--limit` até 1000) evita carregar milhares de links de um abusador de uma vez. `CountLinksByOwner` usa o mesmo índice.
  - **Corrida de cache-aside:** uma instância que leu o estado antigo do Postgres antes do commit pode regravar `link:{code}` depois do `DEL`. A estratégia contra isso é do redirect (story 3) e vale igual para delete e restore do dono. Esta story não cria um mecanismo próprio.

- Observability:
  - Uma linha `slog` JSON em stderr por escrita de moderação: `msg=admin_moderation`, `action` (`delete` | `restore`), `code`, `owner_id`, `prev_deleted_by`, `result` (`deleted` | `took_over` | `noop` | `active` | `expired` | `<error_code>`) e `duration_ms`. Serve de trilha de auditoria da moderação.
  - Falha de `DEL` vira log `level=ERROR` com `msg=cache_invalidation_failed` e o `code`.
  - Sem métricas Prometheus no CLI, porque é um processo curto e não há scrape. O efeito para o visitante aparece nas métricas `shortener_` do redirect (story 3), na troca de `302` para `404` e vice-versa.

- Security/permissions:
  - O limite de permissão é o acesso ao binário com as credenciais de Postgres e Redis vindas do env. Não há auth no CLI e não há endpoint HTTP de admin, que é a superfície que o baseline evita.
  - Os métodos `Admin*` do `LinkService` ignoram o dono de propósito. Só o CLI admin chama esses métodos; nenhum handler HTTP pode chamá-los.
  - `deleted_by`, `owner_id` e `owner_status` só aparecem na saída do admin. Os logs não gravam `original_url` nem dados de API key.
