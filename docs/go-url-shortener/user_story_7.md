# User Story 7

- **Summary:** Dono tira um link do ar e pode trazer de volta se mudar de ideia

## Use Case

- **As a** dono de links
- **I want to** deletar um link e, se precisar, restaurá-lo depois
- **so that** eu pare na hora o acesso a um destino, sem perder o link de vez se o delete foi engano

## Story Flow

Feature nova: não há fluxo de delete/restauração hoje, então há um diagrama só (sem AS IS/TO BE).

```mermaid
flowchart TD
    Start(["Dono chama a API com Authorization: Bearer key"]) --> Auth{"Auth middleware: key válida e dono ativo?"}
    Auth -->|"não"| E401["401 (story 1 / story 9)"]
    Auth -->|"sim"| Op{"Rota"}

    Op -->|"DELETE /links/{code}"| Del["LinkService.DeleteByOwner"]
    Op -->|"POST /links/{code}/restore"| Res["LinkService.RestoreByOwner"]

    Del --> DelUpd["UPDATE links SET deleted_at = now(), deleted_by = owner WHERE code AND owner_id AND deleted_at IS NULL"]
    DelUpd --> DelChanged{"1 linha alterada?"}
    DelChanged -->|"sim"| DelCache["DEL link:{code} no Redis, depois do commit"]
    DelCache --> D204["204 No Content"]
    DelChanged -->|"não"| DelState{"Link existe para este dono?"}
    DelState -->|"sim, já deletado"| DelIdem["DEL link:{code} de novo, estado não muda"]
    DelIdem --> D204
    DelState -->|"não existe ou é de outro dono"| N404["404 link_not_found"]

    Res --> ResUpd["UPDATE links SET deleted_at = NULL, deleted_by = NULL WHERE code AND owner_id AND deleted_by = owner"]
    ResUpd --> ResChanged{"1 linha alterada?"}
    ResChanged -->|"sim"| ResCache["DEL link:{code} no Redis, depois do commit"]
    ResCache --> ResStatus{"agora >= expires_at?"}
    ResStatus -->|"não"| R200a["200 com status active"]
    ResStatus -->|"sim"| R200e["200 com status expired"]
    ResChanged -->|"não"| ResState{"Estado atual do link deste dono"}
    ResState -->|"não existe ou é de outro dono"| N404
    ResState -->|"deleted_at IS NULL"| C409["409 link_not_deleted"]
    ResState -->|"deleted_by = admin"| F403["403 link_restore_forbidden"]

    D204 --> Visit["Próximo GET /{code} em qualquer instância: cache miss, lê o Postgres (story 3)"]
    R200a --> Visit
    R200e --> Visit
    Visit --> VStatus{"Status calculado"}
    VStatus -->|"deleted"| V404["Visitante recebe 404"]
    VStatus -->|"expired"| V410["Visitante recebe 410"]
    VStatus -->|"active"| V302["Visitante recebe 302"]

    classDef ok fill:#90EE90,stroke:#333,stroke-width:2px,color:darkgreen
    classDef err fill:#FFB6C1,stroke:#DC143C,stroke-width:2px,color:black
    classDef step fill:#87CEEB,stroke:#333,stroke-width:2px,color:darkblue
    classDef decision fill:#FFD700,stroke:#333,stroke-width:2px,color:black

    class D204,R200a,R200e,V302 ok
    class E401,N404,C409,F403,V404,V410 err
    class Del,Res,DelUpd,ResUpd,DelCache,DelIdem,ResCache,Visit step
    class Auth,Op,DelChanged,DelState,ResChanged,ResState,ResStatus,VStatus decision
```

## Regras (PRD §5 Delete e restauração)

- O delete é soft: o link sai do ar e os dados ficam para sempre.
- O dono pode restaurar um link que ele mesmo deletou, a qualquer momento.
- Se o link restaurado já passou do `expires_at`, ele volta como expirado (`410`).
- Restaurar um link que não está deletado dá erro.
- O dono não pode restaurar um link deletado pelo admin.
- O delete e a restauração valem na hora para os visitantes.

## Acceptance Criteria

### Cenário: deletar link ativo
- **Dado:** tenho um link ativo
- **Quando:** deleto o link
- **Então:** visitantes passam a receber `404` na hora, e o link aparece como `deleted` no filtro de deletados

```mermaid
sequenceDiagram
    autonumber
    actor Dono
    actor Visitante
    participant H as LinkHandler
    participant S as LinkService
    participant PG as Postgres
    participant Redis
    participant RD as RedirectHandler

    Dono->>H: DELETE /links/{code} (Bearer key)
    H->>S: DeleteByOwner(ownerID, code)
    S->>PG: UPDATE links SET deleted_at = now(), deleted_by = owner WHERE code, owner_id, deleted_at IS NULL
    PG-->>S: 1 linha alterada (commit)
    S->>Redis: DEL link:{code}
    Redis-->>S: OK
    S-->>H: nil
    H-->>Dono: 204 No Content
    Visitante->>RD: GET /{code}
    RD->>Redis: MGET link:{code} e status do dono
    Redis-->>RD: link: miss
    RD->>PG: SELECT link por code
    PG-->>RD: deleted_at preenchido
    RD-->>Visitante: 404 link_not_found
    Dono->>H: GET /links com filtro de deletados (story 5)
    H-->>Dono: 200 com o link e status deleted
```

### Cenário: restaurar antes de expirar
- **Dado:** deletei um link cujo `expires_at` ainda está no futuro
- **Quando:** restauro o link
- **Então:** o link volta a `active`, e os visitantes recebem `302` na hora

```mermaid
sequenceDiagram
    autonumber
    actor Dono
    actor Visitante
    participant H as LinkHandler
    participant S as LinkService
    participant PG as Postgres
    participant Redis
    participant RD as RedirectHandler

    Dono->>H: POST /links/{code}/restore (Bearer key)
    H->>S: RestoreByOwner(ownerID, code)
    S->>PG: UPDATE links SET deleted_at = NULL, deleted_by = NULL WHERE code, owner_id, deleted_by = owner RETURNING *
    PG-->>S: link restaurado, expires_at no futuro (commit)
    S->>Redis: DEL link:{code}
    Redis-->>S: OK
    S-->>H: Link
    H->>H: Status(now) = active
    H-->>Dono: 200 com o link e status active
    Visitante->>RD: GET /{code}
    RD->>Redis: MGET link:{code} e status do dono
    Redis-->>RD: link: miss
    RD->>PG: SELECT link por code
    PG-->>RD: não deletado, expires_at no futuro
    RD-->>Visitante: 302 Location original_url
```

### Cenário: restaurar depois de expirar
- **Dado:** deletei um link cujo `expires_at` já passou
- **Quando:** restauro o link
- **Então:** o link volta como `expired`, e os visitantes recebem `410`

```mermaid
sequenceDiagram
    autonumber
    actor Dono
    actor Visitante
    participant H as LinkHandler
    participant S as LinkService
    participant PG as Postgres
    participant Redis
    participant RD as RedirectHandler

    Dono->>H: POST /links/{code}/restore (Bearer key)
    H->>S: RestoreByOwner(ownerID, code)
    S->>PG: UPDATE links SET deleted_at = NULL, deleted_by = NULL WHERE code, owner_id, deleted_by = owner RETURNING *
    PG-->>S: link restaurado, expires_at no passado (commit)
    S->>Redis: DEL link:{code}
    Redis-->>S: OK
    S-->>H: Link
    H->>H: Status(now) = expired
    H-->>Dono: 200 com o link e status expired
    Visitante->>RD: GET /{code}
    RD->>Redis: MGET link:{code} e status do dono
    Redis-->>RD: link: miss
    RD->>PG: SELECT link por code
    PG-->>RD: não deletado, agora >= expires_at
    RD-->>Visitante: 410 link_expired
```

### Cenário: restaurar link não deletado
- **Dado:** tenho um link ativo
- **Quando:** tento restaurar o link
- **Então:** recebo um erro claro dizendo que o link não está deletado

```mermaid
sequenceDiagram
    autonumber
    actor Dono
    participant H as LinkHandler
    participant S as LinkService
    participant PG as Postgres

    Dono->>H: POST /links/{code}/restore (Bearer key)
    H->>S: RestoreByOwner(ownerID, code)
    S->>PG: UPDATE links SET deleted_at = NULL, deleted_by = NULL WHERE code, owner_id, deleted_by = owner RETURNING *
    PG-->>S: nenhuma linha (pgx.ErrNoRows)
    S->>PG: SELECT deleted_at, deleted_by WHERE code, owner_id
    PG-->>S: deleted_at = NULL
    S-->>H: ErrLinkNotDeleted
    H-->>Dono: 409 link_not_deleted "o link não está deletado"
    Note over PG: Nada é gravado. Cache não é tocado.
```

### Cenário: não restaura delete do admin
- **Dado:** o admin deletou um dos meus links
- **Quando:** tento restaurar o link
- **Então:** a restauração é rejeitada, e o link continua deletado

```mermaid
sequenceDiagram
    autonumber
    actor Dono
    participant H as LinkHandler
    participant S as LinkService
    participant PG as Postgres

    Note over PG: links.deleted_by = admin (moderação, story 8)
    Dono->>H: POST /links/{code}/restore (Bearer key)
    H->>S: RestoreByOwner(ownerID, code)
    S->>PG: UPDATE links SET deleted_at = NULL, deleted_by = NULL WHERE code, owner_id, deleted_by = owner RETURNING *
    PG-->>S: nenhuma linha (pgx.ErrNoRows)
    S->>PG: SELECT deleted_at, deleted_by WHERE code, owner_id
    PG-->>S: deleted_at preenchido, deleted_by = admin
    S-->>H: ErrRestoreForbidden
    H-->>Dono: 403 link_restore_forbidden "este link não pode ser restaurado"
    Note over PG: O link continua deletado. Visitante segue recebendo 404.
```

### Cenário: não restaura depois que o admin assumiu o delete
- **Dado:** deletei um link
- **E dado:** depois disso, o admin moderou esse mesmo link
- **Quando:** tento restaurar o link
- **Então:** a restauração é rejeitada

```mermaid
sequenceDiagram
    autonumber
    actor Dono
    actor Admin
    participant H as LinkHandler
    participant CLI as cmd/admin
    participant S as LinkService
    participant PG as Postgres
    participant Redis

    Dono->>H: DELETE /links/{code} (Bearer key)
    H->>S: DeleteByOwner(ownerID, code)
    S->>PG: UPDATE links SET deleted_at = now(), deleted_by = owner WHERE ... deleted_at IS NULL
    PG-->>S: 1 linha alterada
    S->>Redis: DEL link:{code}
    H-->>Dono: 204 No Content
    Admin->>CLI: links delete {code} (story 8)
    CLI->>S: DeleteByAdmin(code)
    S->>PG: UPDATE links SET deleted_by = admin WHERE code
    PG-->>S: 1 linha alterada (delete passa a ser do admin)
    S->>Redis: DEL link:{code}
    CLI-->>Admin: link moderado
    Dono->>H: POST /links/{code}/restore (Bearer key)
    H->>S: RestoreByOwner(ownerID, code)
    S->>PG: UPDATE ... WHERE code, owner_id, deleted_by = owner RETURNING *
    PG-->>S: nenhuma linha (pgx.ErrNoRows)
    S->>PG: SELECT deleted_at, deleted_by WHERE code, owner_id
    PG-->>S: deleted_by = admin
    S-->>H: ErrRestoreForbidden
    H-->>Dono: 403 link_restore_forbidden
```

### Cenário: deletar link de outro dono
- **Dado:** o link pertence a outro dono
- **Quando:** tento deletar o link
- **Então:** a resposta é a mesma de um link que não existe, e o link continua no ar

```mermaid
sequenceDiagram
    autonumber
    actor Dono as Dono B
    actor Visitante
    participant H as LinkHandler
    participant S as LinkService
    participant PG as Postgres
    participant RD as RedirectHandler

    Note over PG: links.owner_id = Dono A
    Dono->>H: DELETE /links/{code} (Bearer key do Dono B)
    H->>S: DeleteByOwner(ownerB, code)
    S->>PG: UPDATE links SET deleted_at = now(), deleted_by = owner WHERE code, owner_id = ownerB, deleted_at IS NULL
    PG-->>S: 0 linhas alteradas
    S->>PG: SELECT deleted_at, deleted_by WHERE code, owner_id = ownerB
    PG-->>S: nenhuma linha (pgx.ErrNoRows)
    S-->>H: ErrLinkNotFound
    H-->>Dono: 404 link_not_found (igual a code inexistente)
    Visitante->>RD: GET /{code}
    RD-->>Visitante: 302 Location original_url (link do Dono A segue no ar)
```

### Cenário: contador preservado
- **Dado:** um link com `click_count = 10` foi deletado
- **Quando:** restauro o link
- **Então:** o `click_count` continua 10

```mermaid
sequenceDiagram
    autonumber
    actor Dono
    participant H as LinkHandler
    participant S as LinkService
    participant PG as Postgres
    participant Redis

    Note over PG: click_count = 10, deleted_by = owner
    Dono->>H: POST /links/{code}/restore (Bearer key)
    H->>S: RestoreByOwner(ownerID, code)
    S->>PG: UPDATE links SET deleted_at = NULL, deleted_by = NULL WHERE code, owner_id, deleted_by = owner RETURNING *
    PG-->>S: linha com click_count = 10 (coluna não faz parte do SET)
    S->>Redis: DEL link:{code}
    S-->>H: Link
    H-->>Dono: 200 com click_count 10 e last_clicked_at sem mudança
```

## Implementation Details

O repositório ainda não tem código Go. O plano segue o `technical-baseline.md`: chi, pgx + sqlc, goose, camadas `handler` / `service` / `repository` / `cache`, chave `link:{code}`, erro JSON `{"error": {"code", "message"}}`.

- Classes/modules:
  - **`LinkHandler`** (camada handler, novo método em handler existente da API do dono): `DeleteLink` e `RestoreLink`, registrados no grupo de rotas autenticado do router chi. Lê o `ownerID` do contexto (posto pelo auth middleware da story 1), lê `{code}` da URL, chama o service e mapeia os erros para HTTP. Atende AC1 a AC8.
  - **`LinkService`** (camada service): novos métodos `DeleteByOwner` e `RestoreByOwner`, mais os erros sentinela `ErrLinkNotFound`, `ErrLinkNotDeleted` e `ErrRestoreForbidden`. Aqui ficam as regras: delete idempotente, restaurar só delete do próprio dono e invalidar o cache depois do commit. Atende AC1 a AC8.
  - **Queries sqlc de `links`** (camada repository): `SoftDeleteLinkByOwner`, `RestoreLinkByOwner` e `GetLinkDeletionStateByOwner`. Todas filtram por `owner_id`, e é esse filtro que faz o AC7 funcionar. Os UPDATEs condicionais fazem o AC4, o AC5 e o AC6 de forma atômica.
  - **`LinkCache`** (camada cache): `Invalidate(ctx, code)` faz `DEL link:{code}` com retry e um segundo `DEL` cerca de 1s depois (implementação única, ver technical-baseline). É o mesmo método que a story 6 (update de `expires_at`) e a story 8 (moderação) usam. Atende AC1, AC2 e AC3.
  - **`Link.Status(now)`** e a representação JSON do link são reaproveitados da story 5. A resposta do restore usa exatamente esse formato, com `deleted` acima de `expired`. Atende AC2, AC3 e AC8.

- Interface:
  ```go
  // service
  var (
      ErrLinkNotFound     = errors.New("link not found")      // inexistente ou de outro dono
      ErrLinkNotDeleted   = errors.New("link not deleted")    // restore de link não deletado
      ErrRestoreForbidden = errors.New("restore forbidden")   // deleted_by = admin
  )

  func (s *LinkService) DeleteByOwner(ctx context.Context, ownerID UserID, code string) error
  func (s *LinkService) RestoreByOwner(ctx context.Context, ownerID UserID, code string) (Link, error)

  // cache
  type LinkCache interface {
      Invalidate(ctx context.Context, code string) error // DEL link:{code}
  }

  // handler
  func (h *LinkHandler) DeleteLink(w http.ResponseWriter, r *http.Request)
  func (h *LinkHandler) RestoreLink(w http.ResponseWriter, r *http.Request)
  ```
  `UserID` é o tipo de `users.id` definido na story 1.

- API contract:
  - `DELETE /links/{code}` com `Authorization: Bearer <key>`
    - `204 No Content`, sem corpo: o link foi deletado agora **ou já estava deletado** (delete idempotente, ver "Resolvido" no fim desta seção).
    - `404` `{"error":{"code":"link_not_found","message":"link não encontrado"}}`: o code não existe, tem formato inválido ou é de outro dono (AC7).
    - `401`: key ausente, inválida ou revogada (auth middleware, story 1 / story 9).
    - `503` `{"error":{"code":"service_unavailable",...}}`: Postgres fora. `500` `internal_error` para outros erros.
  - `POST /links/{code}/restore` com `Authorization: Bearer <key>` e sem corpo
    - `200` com a mesma representação do detalhe da story 5:
      ```json
      {
        "code": "aZ3k9Qx",
        "short_url": "http://localhost/aZ3k9Qx",
        "original_url": "https://exemplo.com/caminho/longo",
        "created_at": "2026-11-20T10:00:00Z",
        "expires_at": "2026-11-27T10:00:00Z",
        "click_count": 10,
        "last_clicked_at": "2026-11-21T08:12:00Z",
        "status": "active"
      }
      ```
      `status` é `active` (AC2) ou `expired` (AC3). Nunca é `deleted` numa resposta `200`.
    - `409` `{"error":{"code":"link_not_deleted","message":"o link não está deletado"}}` (AC4).
    - `403` `{"error":{"code":"link_restore_forbidden","message":"este link não pode ser restaurado"}}` (AC5, AC6). A mensagem é neutra e não fala de moderação, porque o PRD deixa "indicação de moderação para o dono" fora do escopo.
    - `404` `link_not_found` (inexistente ou de outro dono), `401`, `503` e `500`, iguais aos do DELETE.
  - Ordem de checagem no restore: primeiro posse (`404`), depois "não deletado" (`409`), depois "delete do admin" (`403`). Um dono nunca recebe `403` ou `409` para um link de outro dono, então essas respostas não revelam que o link existe.

- Code samples:
  ```sql
  -- queries/links.sql (sqlc)

  -- name: SoftDeleteLinkByOwner :execrows
  UPDATE links
  SET deleted_at = now(), deleted_by = 'owner'
  WHERE code = @code AND owner_id = @owner_id AND deleted_at IS NULL;

  -- name: RestoreLinkByOwner :one
  UPDATE links
  SET deleted_at = NULL, deleted_by = NULL
  WHERE code = @code
    AND owner_id = @owner_id
    AND deleted_at IS NOT NULL
    AND deleted_by = 'owner'
  RETURNING *;

  -- name: GetLinkDeletionStateByOwner :one
  SELECT deleted_at, deleted_by
  FROM links
  WHERE code = @code AND owner_id = @owner_id;
  ```
  Nenhuma das queries toca em `click_count` nem em `last_clicked_at` (AC8). O `deleted_at IS NULL` no delete impede que um segundo delete sobrescreva o `deleted_at` original. Também impede que o dono troque `deleted_by = 'admin'` por `'owner'` e ganhe o direito de restaurar.

  ```go
  // LinkService.DeleteByOwner (AC1, AC7 e delete repetido)
  func (s *LinkService) DeleteByOwner(ctx context.Context, ownerID UserID, code string) error {
      n, err := s.q.SoftDeleteLinkByOwner(ctx, repository.SoftDeleteLinkByOwnerParams{Code: code, OwnerID: ownerID})
      if err != nil {
          return fmt.Errorf("soft delete link: %w", err)
      }
      if n == 0 {
          if _, err := s.q.GetLinkDeletionStateByOwner(ctx, repository.GetLinkDeletionStateByOwnerParams{Code: code, OwnerID: ownerID}); err != nil {
              if errors.Is(err, pgx.ErrNoRows) {
                  s.metrics.Deletions.WithLabelValues("owner", "not_found").Inc()
                  return ErrLinkNotFound
              }
              return fmt.Errorf("load link state: %w", err)
          }
          // já deletado (pelo dono ou pelo admin): idempotente, estado não muda.
          // Repete o DEL para que um retry do cliente também conserte um cache antigo.
          s.invalidate(ctx, code, "delete")
          s.metrics.Deletions.WithLabelValues("owner", "already_deleted").Inc()
          return nil
      }
      s.invalidate(ctx, code, "delete")
      s.metrics.Deletions.WithLabelValues("owner", "deleted").Inc()
      s.log.InfoContext(ctx, "link deleted", "code", code, "owner_id", ownerID, "actor", "owner")
      return nil
  }
  ```

  ```go
  // LinkService.RestoreByOwner (AC2 a AC6, AC8)
  func (s *LinkService) RestoreByOwner(ctx context.Context, ownerID UserID, code string) (Link, error) {
      row, err := s.q.RestoreLinkByOwner(ctx, repository.RestoreLinkByOwnerParams{Code: code, OwnerID: ownerID})
      if err == nil {
          s.invalidate(ctx, code, "restore")
          s.metrics.Restores.WithLabelValues("owner", "restored").Inc()
          s.log.InfoContext(ctx, "link restored", "code", code, "owner_id", ownerID, "actor", "owner")
          return linkFromRow(row), nil
      }
      if !errors.Is(err, pgx.ErrNoRows) {
          return Link{}, fmt.Errorf("restore link: %w", err)
      }
      st, err := s.q.GetLinkDeletionStateByOwner(ctx, repository.GetLinkDeletionStateByOwnerParams{Code: code, OwnerID: ownerID})
      switch {
      case errors.Is(err, pgx.ErrNoRows):
          return Link{}, s.restoreRejected(ErrLinkNotFound, "not_found")
      case err != nil:
          return Link{}, fmt.Errorf("load link state: %w", err)
      case !st.DeletedAt.Valid:
          return Link{}, s.restoreRejected(ErrLinkNotDeleted, "not_deleted")
      default: // deleted_by = 'admin'
          return Link{}, s.restoreRejected(ErrRestoreForbidden, "forbidden")
      }
  }
  ```

  ```go
  // LinkService.invalidate: DEL depois do commit, igual para delete, restore e update (story 6)
  func (s *LinkService) invalidate(ctx context.Context, code, op string) {
      // WithoutCancel: se o cliente desconectar, a invalidação não é cancelada.
      ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.cfg.CacheInvalidateTimeout)
      defer cancel()
      err := s.cache.Invalidate(ctx, code) // retry e segundo DEL ficam no LinkCache
      if err == nil {
          return
      }
      s.metrics.CacheInvalidationErrors.WithLabelValues(op).Inc()
      s.log.ErrorContext(ctx, "cache invalidation failed", "code", code, "op", op, "err", err)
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
  // LinkHandler
  func (h *LinkHandler) DeleteLink(w http.ResponseWriter, r *http.Request) {
      code := chi.URLParam(r, "code")
      if !shortcode.Valid(code) { // base62, 7 caracteres (story 2); evita ida ao banco
          writeError(w, http.StatusNotFound, "link_not_found", "link não encontrado")
          return
      }
      if err := h.links.DeleteByOwner(r.Context(), auth.UserIDFrom(r.Context()), code); err != nil {
          h.writeServiceError(w, r, err)
          return
      }
      w.WriteHeader(http.StatusNoContent)
  }

  func (h *LinkHandler) RestoreLink(w http.ResponseWriter, r *http.Request) {
      code := chi.URLParam(r, "code")
      if !shortcode.Valid(code) {
          writeError(w, http.StatusNotFound, "link_not_found", "link não encontrado")
          return
      }
      link, err := h.links.RestoreByOwner(r.Context(), auth.UserIDFrom(r.Context()), code)
      if err != nil {
          h.writeServiceError(w, r, err)
          return
      }
      writeJSON(w, http.StatusOK, toLinkResponse(link, h.clock.Now(), h.cfg.BaseURL)) // presenter da story 5
  }

  // mapa de erros compartilhado pelos handlers do dono
  var serviceErrors = map[error]struct{ status int; code, msg string }{
      service.ErrLinkNotFound:     {http.StatusNotFound, "link_not_found", "link não encontrado"},
      service.ErrLinkNotDeleted:   {http.StatusConflict, "link_not_deleted", "o link não está deletado"},
      service.ErrRestoreForbidden: {http.StatusForbidden, "link_restore_forbidden", "este link não pode ser restaurado"},
  }
  ```

  ```go
  // router (cmd/api): rotas no grupo autenticado
  r.Group(func(r chi.Router) {
      r.Use(authMiddleware)
      r.Delete("/links/{code}", linkHandler.DeleteLink)
      r.Post("/links/{code}/restore", linkHandler.RestoreLink)
  })
  ```

- Data/schema:
  - Não há tabela nova. A story usa `links.deleted_at` (`timestamptz NULL`) e `links.deleted_by` (`text NULL`, `owner` | `admin`), que já estão no baseline e são criadas na migration de `links` (story 2).
  - A story precisa destas constraints. Se a migration de `links` ainda não as tiver, uma migration goose adiciona:
    ```sql
    -- +goose Up
    ALTER TABLE links
      ADD CONSTRAINT links_deleted_by_check CHECK (deleted_by IN ('owner', 'admin')),
      ADD CONSTRAINT links_deleted_consistency CHECK ((deleted_at IS NULL) = (deleted_by IS NULL));
    -- +goose Down
    ALTER TABLE links
      DROP CONSTRAINT links_deleted_consistency,
      DROP CONSTRAINT links_deleted_by_check;
    ```
  - Não precisa de índice novo. O índice único em `code` atende às três queries (o `owner_id` é só um filtro sobre a única linha encontrada).
  - O restore limpa `deleted_at` e `deleted_by`. O banco não guarda o histórico de deletes e restaurações; esse rastro fica nos logs (ver Observability). Os dados do link nunca são apagados.
  - `deleted_at = now()` usa o relógio do Postgres, então é o mesmo em todas as instâncias.

- Error handling:
  - O link não existe, é de outro dono ou o code tem formato inválido: `ErrLinkNotFound` e `404 link_not_found`, a mesma resposta do baseline para "link de outro dono" (AC7).
  - Restore de link não deletado: `ErrLinkNotDeleted` e `409 link_not_deleted` (AC4).
  - Restore de link com `deleted_by = 'admin'`: `ErrRestoreForbidden` e `403 link_restore_forbidden`. Nada é gravado e o link continua deletado (AC5, AC6).
  - Corridas: o UPDATE condicional é atômico. Se o admin modera e o dono restaura ao mesmo tempo, o lock de linha do Postgres põe os dois em ordem. Se o admin vence, o `WHERE deleted_by = 'owner'` do restore falha e o dono recebe `403`. Se o dono vence, o link volta e o admin modera em seguida. Se o estado muda entre o UPDATE que não alterou nada e o SELECT de classificação, a resposta mostra o estado mais novo, o que é aceitável.
  - Postgres fora ou com timeout: o erro sobe com wrap e o handler responde `503 service_unavailable` (ou `500` para erros que não são de conexão). Nada é invalidado no cache, porque nada foi gravado.
  - Falha no `DEL` do Redis depois do commit: o código tenta 3 vezes com backoff curto, depois registra log `error` e soma 1 na métrica. A resposta continua `204`/`200`, porque o Postgres é a fonte da verdade e o write já foi gravado. Se o Redis estiver todo fora, o redirect já lê do Postgres (story 3), então não serve estado antigo. O risco que sobra é uma falha parcial, e o TTL do cache da story 3 limita essa janela.

- Dependencies/integration points:
  - Story 1: o auth middleware põe o `UserID` no contexto e define o tipo de `users.id`. Dono revogado recebe `401` antes de chegar a esta story.
  - Story 2: a migration de `links` com `deleted_at`/`deleted_by`, e o validador de formato do code (`shortcode.Valid`).
  - Story 3: o redirect aplica `404` > `410` > `302` sobre o estado lido depois do cache miss. O preenchimento do cache-aside e o TTL estão lá.
  - Story 5: `Link.Status(now)`, o presenter `toLinkResponse` e o filtro de deletados usado no AC1.
  - Story 6: usa o mesmo `LinkService.invalidate` / `LinkCache.Invalidate`.
  - Story 8: o delete do admin precisa gravar `deleted_by = 'admin'` **também quando o link já está deletado pelo dono** (pode manter o `deleted_at` original). O AC6 depende disso. O restore do admin é outra query, sem o filtro `deleted_by = 'owner'` e sem filtro de dono.
  - Story 4: o `ClickCounter` só faz `click_count = click_count + n` e `last_clicked_at`. Ele não toca nas colunas de delete, então um lote pendente que chega depois de um delete ou de um restore não interfere (AC8).
  - Story 9: nenhum rate limit nestas rotas (PRD §5), só o limite por IP de auth inválida, que fica no middleware.

- Non-functional requirements:
  - Invalidação imediata entre instâncias: só `DEL link:{code}` no Redis compartilhado, sem cache local (baseline). O `DEL` roda depois do commit, nunca antes, para que um cache miss concorrente não leia o estado antigo e grave de novo no cache depois do `DEL`. Ainda sobra uma corrida pequena do cache-aside: um redirect lê a linha antes do commit e grava no cache depois do `DEL`. O preenchimento do cache da story 3 cuida disso (o TTL limita a janela). Esta story não muda essa regra.
  - Custo: delete e restore fazem 1 query no caminho feliz e 2 quando são rejeitados, mais 1 `DEL`. Não há transação explícita: as duas queries são independentes e cada UPDATE é atômico.
  - O contador fica preservado por construção: nenhuma query desta story escreve em `click_count` ou `last_clicked_at`, e a concorrência com o `ClickCounter` fica em ordem pelo lock de linha, sem que uma escrita perca a outra.

- Observability:
  - Logs `slog` JSON em nível `info`: `link deleted` e `link restored`, com `code`, `owner_id` e `actor=owner`. É o único histórico de delete e restore. Rejeições (`not_found`, `not_deleted`, `forbidden`) vão em nível `debug` para não poluir os logs.
  - Métricas Prometheus:
    - `shortener_link_deletions_total{actor="owner", result="deleted|already_deleted|not_found"}`
    - `shortener_link_restores_total{actor="owner", result="restored|not_deleted|forbidden|not_found"}`
    - `shortener_cache_invalidation_errors_total{op="delete|restore|update"}`
  - Alerta: `increase(shortener_cache_invalidation_errors_total[5m]) > 0`, porque quebra a garantia de "vale na hora".

- Security/permissions:
  - A autorização é o `owner_id = @owner_id` em todas as queries. Não existe caminho que leia ou altere o link de outro dono, e a resposta para link alheio é idêntica à de link inexistente (`404`), o que impede descobrir codes de outros donos.
  - `403` e `409` só saem depois que a posse foi confirmada, então também não vazam que o link existe.
  - O dono nunca consegue virar um delete de admin em delete de dono: o delete repetido não reescreve `deleted_by`, e o restore exige `deleted_by = 'owner'`.
  - A mensagem do `403` não fala de moderação (PRD §8: indicação de moderação fora do escopo).

- Resolvido (era Technical detail deferred: delete de link já deletado): `DELETE` de um link já deletado responde **`204`, idempotente**, e não muda `deleted_at` nem `deleted_by`. Os motivos:
  1. `DELETE` é idempotente na semântica HTTP (RFC 9110), e o dono usa a API por scripts que podem repetir a chamada.
  2. A resposta precisa ser a mesma para delete do dono e delete do admin; senão o dono descobriria a moderação, que o PRD deixa fora do escopo.
  3. Não reescrever `deleted_by` impede que o dono "pegue de volta" um delete do admin.
