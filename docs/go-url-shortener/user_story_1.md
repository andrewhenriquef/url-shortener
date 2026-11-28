# User Story 1

- **Summary:** Admin emite e controla API keys para decidir quem pode usar o serviço

## Use Case

- **As a** operador (admin) do URL shortener
- **I want to** criar usuários com API key e revogar, rotacionar ou reemitir essas keys pelo CLI admin
- **so that** só pessoas autorizadas gerenciem links, e eu possa cortar o acesso de um abusador na hora sem perder dados

## Story Flow

```mermaid
flowchart TD
    Admin(["Admin no terminal"]) --> CLI["CLI admin: admin user ..."]
    CLI --> Cmd{"Comando"}

    Cmd -->|create| Create["UserService.Create<br/>tx: INSERT users + INSERT api_keys com key_hash"]
    Create --> ShowCreate["Mostra user_id + api_key uma única vez<br/>banco guarda só SHA-256"]
    ShowCreate --> Ok(["exit 0"])

    Cmd -->|"revoke / rotate / reissue / sync-cache"| Lock["tx: SELECT users WHERE id FOR UPDATE"]
    Lock --> Exists{"Usuário existe?"}
    Exists -->|não| NotFound["stderr: usuário não encontrado<br/>exit 3"]
    Exists -->|sim| Which{"Comando"}

    Which -->|revoke| RvSt{"status?"}
    RvSt -->|active| Rv["users.status = revoked<br/>api_keys.revoked_at = now()<br/>COMMIT"]
    RvSt -->|revoked| RvNoop["COMMIT sem mudança<br/>aviso: já estava revogado"]
    Rv --> SetRev["Redis: SET user:{id}:status revoked"]
    RvNoop --> SetRev

    Which -->|rotate| RoSt{"status?"}
    RoSt -->|revoked| RoErr["Recusa: use admin user reissue<br/>exit 4"]
    RoSt -->|active| Ro["revoga key ativa + INSERT key nova<br/>COMMIT"]
    Ro --> ShowRo["Mostra key nova uma única vez"]
    ShowRo --> Ok

    Which -->|reissue| ReSt{"status?"}
    ReSt -->|active| ReErr["Recusa: use admin user rotate<br/>exit 4"]
    ReSt -->|revoked| Re["users.status = active + INSERT key nova<br/>COMMIT"]
    Re --> ShowRe["Mostra key nova uma única vez"]
    ShowRe --> SetAct["Redis: SET user:{id}:status active"]

    Which -->|sync-cache| Sync["lê users.status<br/>COMMIT"]
    Sync --> SetSync["Redis: SET user:{id}:status com o valor do banco"]

    SetRev --> CacheOk{"Redis gravou?<br/>até 3 tentativas"}
    SetAct --> CacheOk
    SetSync --> CacheOk
    CacheOk -->|sim| Ok
    CacheOk -->|não| CacheErr["stderr: banco alterado, cache não<br/>rode admin user sync-cache ID<br/>exit 5"]

    subgraph OwnerAPI["API do dono, qualquer instância"]
        Req["Requisição com Authorization: Bearer key"] --> MW["AuthMiddleware"]
        MW --> Auth["UserService.Authenticate<br/>sha256 da key, api_keys JOIN users<br/>key não revogada e status active"]
        Auth --> AuthOk{"Achou usuário?"}
        AuthOk -->|sim| Handler["Handler do dono com user_id no contexto"]
        AuthOk -->|não| Deny["401 unauthorized"]
    end

    subgraph Redirect["Redirect GET /{code}, story 3"]
        Visit["Visitante: GET /{code}"] --> ReadCache["Redis: lê link:{code} e user:{owner_id}:status"]
        ReadCache --> StHit{"status no cache?"}
        StHit -->|não| PgFill["Postgres: users.status<br/>SET NX user:{id}:status"]
        StHit -->|sim| Owner{"dono revogado?"}
        PgFill --> Owner
        Owner -->|sim| R404["404 link_not_found"]
        Owner -->|não| LinkSt{"status do link"}
        LinkSt -->|deleted| R404
        LinkSt -->|expired| R410["410 link_expired"]
        LinkSt -->|active| R302["302 para original_url"]
    end

    SetRev -.->|próxima requisição| ReadCache
    SetAct -.->|próxima requisição| ReadCache

    classDef cli fill:#87CEEB,stroke:#333,stroke-width:2px,color:darkblue
    classDef decision fill:#FFD700,stroke:#333,stroke-width:2px,color:black
    classDef store fill:#E6E6FA,stroke:#333,stroke-width:2px,color:darkblue
    classDef ok fill:#90EE90,stroke:#333,stroke-width:2px,color:darkgreen
    classDef err fill:#FFB6C1,stroke:#DC143C,stroke-width:2px,color:black

    class CLI,Create,Lock,Rv,RvNoop,Ro,Re,Sync,MW,Auth,Visit,Req cli
    class Cmd,Exists,Which,RvSt,RoSt,ReSt,CacheOk,AuthOk,StHit,Owner,LinkSt decision
    class SetRev,SetAct,SetSync,ReadCache,PgFill store
    class Ok,ShowCreate,ShowRo,ShowRe,Handler,R302 ok
    class NotFound,RoErr,ReErr,CacheErr,Deny,R404,R410 err
```

## Regras (PRD §5 CLI admin)

- Usuário é identificado por um ID gerado pelo sistema.
- A key aparece uma única vez, na criação, na rotação ou na reemissão. O sistema guarda só o hash.
- A revogação corta o acesso à API, e todos os links do usuário passam a responder `404` na hora.
- A rotação invalida a key antiga na hora. Ela é recusada para usuário revogado.
- A reemissão reativa um usuário revogado. Os links dele que não estão expirados nem deletados voltam a redirecionar.

## Acceptance Criteria

### Cenário: criar usuário
- **Dado:** sou o admin com acesso ao CLI
- **Quando:** crio um usuário novo
- **Então:** recebo o ID gerado e a API key, e a key não pode ser consultada de novo depois

```mermaid
sequenceDiagram
    autonumber
    actor Admin
    participant CLI as CLI admin
    participant US as UserService
    participant KG as APIKey generator
    participant DB as Postgres

    Admin->>CLI: admin user create
    CLI->>+US: Create(ctx)
    US->>+KG: NewAPIKey()
    KG-->>-US: raw = usk_ + 32 bytes crypto/rand em base64url, hash = sha256(raw)
    US->>DB: BEGIN
    US->>DB: INSERT INTO users DEFAULT VALUES RETURNING id
    DB-->>US: id (uuid)
    US->>DB: INSERT INTO api_keys (user_id, key_hash)
    US->>DB: COMMIT
    US-->>-CLI: CreatedUser com ID e APIKey
    CLI-->>Admin: stdout com user_id, api_key e aviso de que a key não será mostrada de novo
    Note over DB: api_keys guarda só key_hash (bytea). Nenhum comando ou query devolve a key.
```

### Cenário: key nova funciona na API
- **Dado:** um usuário foi criado e recebeu a key
- **Quando:** o usuário chama a API do dono com essa key
- **Então:** o acesso é aceito

```mermaid
sequenceDiagram
    autonumber
    actor Dono
    participant TR as Traefik
    participant MW as AuthMiddleware
    participant US as UserService
    participant DB as Postgres
    participant H as Handler do dono

    Dono->>TR: GET /links com Authorization: Bearer usk_...
    TR->>MW: repassa para uma instância da API
    MW->>MW: extrai o token do header Bearer
    MW->>+US: Authenticate(ctx, rawKey)
    US->>US: hash = sha256(rawKey)
    US->>DB: SELECT u.id FROM api_keys k JOIN users u WHERE k.key_hash = hash AND k.revoked_at IS NULL AND u.status = 'active'
    DB-->>US: user_id
    US-->>-MW: user_id
    MW->>H: next com user_id no contexto
    H-->>Dono: 200 com a resposta do endpoint
```

### Cenário: revogar key bloqueia a API
- **Dado:** um usuário ativo com key válida
- **E dado:** revoguei a key desse usuário
- **Quando:** o usuário chama a API do dono com a key revogada
- **Então:** o acesso é negado

```mermaid
sequenceDiagram
    autonumber
    actor Admin
    participant CLI as CLI admin
    actor Dono
    participant MW as AuthMiddleware
    participant US as UserService
    participant DB as Postgres
    participant R as Redis

    Admin->>CLI: admin user revoke USER_ID
    CLI->>US: Revoke(ctx, id)
    US->>DB: tx com users.status = revoked e api_keys.revoked_at = now(), COMMIT
    US->>R: SET user:{id}:status revoked
    US-->>CLI: RevokeResult
    CLI-->>Admin: usuário USER_ID revogado
    Dono->>MW: GET /links com Authorization: Bearer key revogada
    MW->>+US: Authenticate(ctx, rawKey)
    US->>DB: SELECT por key_hash com revoked_at IS NULL e status active
    DB-->>US: nenhuma linha
    US-->>-MW: ErrUnauthorized
    MW-->>Dono: 401 com WWW-Authenticate: Bearer e erro unauthorized
```

### Cenário: revogar key derruba os links do usuário na hora
- **Dado:** um usuário com links ativos e expirados
- **E dado:** revoguei a key desse usuário
- **Quando:** um visitante acessa qualquer link desse usuário, em qualquer instância, logo depois da revogação
- **Então:** o visitante recebe `404` com uma mensagem curta

```mermaid
sequenceDiagram
    autonumber
    actor Admin
    participant CLI as CLI admin
    participant US as UserService
    participant DB as Postgres
    participant R as Redis
    actor Visitante
    participant TR as Traefik
    participant B as Instância B da API

    Admin->>CLI: admin user revoke USER_ID
    CLI->>+US: Revoke(ctx, id)
    US->>DB: BEGIN e SELECT id, status FROM users WHERE id = USER_ID FOR UPDATE
    DB-->>US: status = active
    US->>DB: UPDATE users SET status = 'revoked', status_changed_at = now()
    US->>DB: UPDATE api_keys SET revoked_at = now() WHERE user_id = USER_ID AND revoked_at IS NULL
    US->>DB: COMMIT
    US->>R: SET user:{id}:status revoked, sem TTL
    R-->>US: OK
    US-->>-CLI: RevokeResult com AlreadyRevoked = false
    CLI-->>Admin: usuário USER_ID revogado
    Note over US,R: 1 escrita no Redis. Nenhum link é lido nem alterado.
    Visitante->>TR: GET /{code} de um link ativo ou expirado do usuário
    TR->>B: encaminha para outra instância
    B->>R: lê link:{code} e user:{owner_id}:status
    R-->>B: link com owner_id e status revoked
    B-->>Visitante: 404 com corpo curto not_found
```

### Cenário: rotacionar key invalida a antiga na hora
- **Dado:** um usuário ativo com key A
- **E dado:** rotacionei a key e recebi a key B
- **Quando:** o usuário chama a API com a key A
- **Então:** o acesso é negado, e a key B funciona

```mermaid
sequenceDiagram
    autonumber
    actor Admin
    participant CLI as CLI admin
    participant US as UserService
    participant DB as Postgres
    actor Dono
    participant MW as AuthMiddleware

    Admin->>CLI: admin user rotate USER_ID
    CLI->>+US: Rotate(ctx, id)
    US->>DB: BEGIN e SELECT id, status FROM users WHERE id = USER_ID FOR UPDATE
    DB-->>US: status = active
    US->>DB: UPDATE api_keys SET revoked_at = now() WHERE user_id = USER_ID AND revoked_at IS NULL
    US->>DB: INSERT INTO api_keys (user_id, key_hash = sha256 da key B)
    US->>DB: COMMIT
    US-->>-CLI: IssuedKey com a key B
    CLI-->>Admin: stdout com a key B, mostrada uma única vez
    Dono->>MW: GET /links com Bearer key A
    MW->>US: Authenticate(ctx, keyA)
    US->>DB: SELECT por sha256 da key A
    DB-->>US: nenhuma linha, key A tem revoked_at
    US-->>MW: ErrUnauthorized
    MW-->>Dono: 401 unauthorized
    Dono->>MW: GET /links com Bearer key B
    MW->>US: Authenticate(ctx, keyB)
    US->>DB: SELECT por sha256 da key B
    DB-->>US: user_id
    US-->>MW: user_id
    MW-->>Dono: 200 pelo handler do dono
```

### Cenário: rotação de usuário revogado é recusada
- **Dado:** um usuário revogado
- **Quando:** tento rotacionar a key dele
- **Então:** o CLI recusa e diz que é preciso reemitir a key

```mermaid
sequenceDiagram
    autonumber
    actor Admin
    participant CLI as CLI admin
    participant US as UserService
    participant DB as Postgres

    Admin->>CLI: admin user rotate USER_ID
    CLI->>+US: Rotate(ctx, id)
    US->>DB: BEGIN e SELECT id, status FROM users WHERE id = USER_ID FOR UPDATE
    DB-->>US: status = revoked
    US->>DB: ROLLBACK
    US-->>-CLI: ErrUserRevoked
    CLI-->>Admin: stderr com usuário USER_ID está revogado, use admin user reissue USER_ID, exit 4
    Note over CLI,DB: Nada muda no Postgres nem no Redis. Nenhuma key é gerada.
```

### Cenário: reemitir key reativa usuário e links
- **Dado:** um usuário revogado com um link ativo (não expirado, não deletado)
- **E dado:** reemiti a key do usuário
- **Quando:** um visitante acessa esse link
- **Então:** o visitante recebe `302` para o destino

```mermaid
sequenceDiagram
    autonumber
    actor Admin
    participant CLI as CLI admin
    participant US as UserService
    participant DB as Postgres
    participant R as Redis
    actor Visitante
    participant API as Instância da API

    Admin->>CLI: admin user reissue USER_ID
    CLI->>+US: Reissue(ctx, id)
    US->>DB: BEGIN e SELECT id, status FROM users WHERE id = USER_ID FOR UPDATE
    DB-->>US: status = revoked
    US->>DB: UPDATE users SET status = 'active', status_changed_at = now()
    US->>DB: INSERT INTO api_keys (user_id, key_hash da key nova)
    US->>DB: COMMIT
    US->>R: SET user:{id}:status active, sem TTL
    R-->>US: OK
    US-->>-CLI: IssuedKey com a key nova
    CLI-->>Admin: stdout com a key nova, mostrada uma única vez
    Visitante->>API: GET /{code} de link não expirado e não deletado
    API->>R: lê link:{code} e user:{owner_id}:status
    R-->>API: link com deleted_at nulo, expires_at no futuro, status active
    API-->>Visitante: 302 com Location = original_url
```

### Cenário: reemissão não ressuscita links expirados ou deletados
- **Dado:** um usuário revogado com um link expirado e um link deletado
- **E dado:** reemiti a key do usuário
- **Quando:** um visitante acessa esses links
- **Então:** o link expirado responde `410` e o deletado responde `404`

```mermaid
sequenceDiagram
    autonumber
    actor Admin
    participant CLI as CLI admin
    participant US as UserService
    participant DB as Postgres
    participant R as Redis
    actor Visitante
    participant API as Instância da API

    Admin->>CLI: admin user reissue USER_ID
    CLI->>US: Reissue(ctx, id)
    US->>DB: tx com users.status = active e INSERT da key nova, COMMIT
    Note over US,DB: Só users e api_keys mudam. Nenhuma linha de links é tocada.
    US->>R: SET user:{id}:status active
    US-->>CLI: IssuedKey
    CLI-->>Admin: stdout com a key nova
    Visitante->>API: GET /{codeExpirado}
    API->>R: lê link:{codeExpirado} e user:{owner_id}:status
    R-->>API: status active, link com expires_at no passado
    API-->>Visitante: 410 com corpo curto gone
    Visitante->>API: GET /{codeDeletado}
    API->>R: lê link:{codeDeletado} e user:{owner_id}:status
    R-->>API: status active, link com deleted_at preenchido
    API-->>Visitante: 404 com corpo curto not_found
```

## Implementation Details

Feature nova: o repositório começa vazio e não há fluxo AS IS. Esta story cria a base de identidade que as outras usam: as tabelas `users` e `api_keys`, o `UserService`, o `AuthMiddleware`, a escrita de `user:{id}:status` e os comandos `admin user ...` do binário `cmd/admin`.

### Decisões que fecham os 🔧 da story

- **Revogar usuário já revogado:** operação idempotente. O comando sai com `exit 0` e mostra `usuário <id> já estava revogado; nada mudou no banco`. Mesmo assim ele grava de novo `user:{id}:status = revoked` no Redis, então rodar `revoke` outra vez também corrige um cache dessincronizado.
- **Reemitir key de usuário ativo:** é recusado com `exit 4` e a mensagem `usuário <id> está ativo; use admin user rotate <id>`. É o espelho da regra do PRD "rotação de revogado é recusada, exige reemissão": cada comando vale para um único estado, e nenhum comando troca a key "por acaso".
- **Invalidação imediata na revogação:** segue o baseline. O CLI faz 1 `SET user:{id}:status` depois do commit, sem percorrer os links. Esta story fixa três detalhes:
  - a chave de status **não tem TTL**, porque é 1 chave pequena por usuário;
  - o CLI escreve com `SET` incondicional, e o redirect (story 3) só preenche essa chave com `SET NX`. Assim, um redirect que leu o Postgres antes do commit nunca sobrescreve a escrita do admin;
  - se a escrita no Redis falhar depois de 3 tentativas, o CLI sai com `exit 5` e manda rodar `admin user sync-cache <id>`. Esse comando é idempotente: lê `users.status` e grava o valor no Redis.

### Itens

- Classes/modules:
  - **Migration goose `create_users_and_api_keys`** (novo): cria as tabelas `users` e `api_keys`. Serve AC1 a AC8.
  - **Queries sqlc de usuário e key** (novo, camada repository): `CreateUser`, `InsertAPIKey`, `GetUserForUpdate`, `SetUserStatus`, `RevokeActiveKeys`, `GetActiveUserIDByKeyHash`, `GetUserStatus`. Mais um wrapper `UserRepository` com `InTx`. Serve AC1 a AC8.
  - **Gerador de API key** (novo, service): `NewAPIKey` e `HashAPIKey`. Serve AC1, AC5 e AC7.
  - **`UserService`** (novo, service): `Create`, `Revoke`, `Rotate`, `Reissue`, `SyncStatusCache` e `Authenticate`. Serve AC1 a AC8.
  - **`UserStatusCache`** (novo, cache): `SetUserStatus` (SET, usado pelo CLI) e `FillUserStatus` (SET NX, para a story 3), mais o helper `UserStatusKey`. Serve AC4, AC7 e AC8.
  - **`AuthMiddleware`** mais o helper de contexto `UserIDFromContext` (novo, handler). Envolve o grupo de rotas do dono. Serve AC2, AC3 e AC5.
  - **CLI admin, grupo `user`** (novo, `cmd/admin`): `create`, `revoke`, `rotate`, `reissue` e `sync-cache`, com dispatch feito pelo `flag` da stdlib, sem dependência nova. Serve AC1 e AC3 a AC8.
- Interface:
  ```go
  package service

  type UserStatus string

  const (
      StatusActive  UserStatus = "active"
      StatusRevoked UserStatus = "revoked"
  )

  var (
      ErrUserNotFound = errors.New("user not found")
      ErrUserRevoked  = errors.New("user is revoked")        // rotate em usuário revogado
      ErrUserActive   = errors.New("user is active")         // reissue em usuário ativo
      ErrUnauthorized = errors.New("invalid or missing api key")
  )

  // CacheSyncErr != nil: o banco foi alterado, mas o Redis não. O resultado continua válido.
  type CreatedUser  struct { ID uuid.UUID; APIKey string }
  type IssuedKey    struct { UserID uuid.UUID; APIKey string; CacheSyncErr error }
  type RevokeResult struct { AlreadyRevoked bool; CacheSyncErr error }

  type UserStatusWriter interface {
      SetUserStatus(ctx context.Context, id uuid.UUID, s UserStatus) error
  }

  func (s *UserService) Create(ctx context.Context) (CreatedUser, error)
  func (s *UserService) Revoke(ctx context.Context, id uuid.UUID) (RevokeResult, error)
  func (s *UserService) Rotate(ctx context.Context, id uuid.UUID) (IssuedKey, error)
  func (s *UserService) Reissue(ctx context.Context, id uuid.UUID) (IssuedKey, error)
  func (s *UserService) SyncStatusCache(ctx context.Context, id uuid.UUID) (UserStatus, error)
  func (s *UserService) Authenticate(ctx context.Context, rawKey string) (uuid.UUID, error)
  ```
  ```go
  package handler

  type Authenticator interface {
      Authenticate(ctx context.Context, rawKey string) (uuid.UUID, error)
  }

  func AuthMiddleware(auth Authenticator, m *Metrics) func(http.Handler) http.Handler
  func UserIDFromContext(ctx context.Context) (uuid.UUID, bool)
  ```
- API contract:
  - **Header de auth** em todas as rotas do dono: `Authorization: Bearer <key>`. O esquema `Bearer` aceita qualquer caixa. A key tem o formato `usk_` + 43 caracteres base64url.
  - **Sucesso:** a requisição segue para o handler com o `user_id` no contexto. O status vem do endpoint.
  - **Key ausente, malformada, desconhecida, rotacionada ou de usuário revogado:** `401`, com o header `WWW-Authenticate: Bearer` e o corpo
    ```json
    {"error": {"code": "unauthorized", "message": "API key inválida ou ausente"}}
    ```
    A resposta é a mesma em todos esses casos. Ela não diz se a key existe nem se o usuário está revogado.
  - **Postgres indisponível durante a auth:** `503` com `{"error": {"code": "service_unavailable", "message": "serviço temporariamente indisponível"}}`.
  - **Contrato do CLI** (stdout para o resultado, stderr para erro):

    | Comando | Sucesso (stdout, exit 0) | Recusa / erro (stderr) |
    |---|---|---|
    | `admin user create` | `user_id: <uuid>` + `api_key: usk_...` + `ATENÇÃO: guarde a key agora; ela não será mostrada de novo.` | falha de banco → exit 1 |
    | `admin user revoke <id>` | `usuário <id> revogado` ou `usuário <id> já estava revogado; nada mudou no banco` | não existe → exit 3; Redis não sincronizou → exit 5 |
    | `admin user rotate <id>` | `user_id` + `api_key` nova + aviso | não existe → exit 3; revogado → `usuário <id> está revogado; use admin user reissue <id>`, exit 4 |
    | `admin user reissue <id>` | `user_id` + `api_key` nova + aviso | não existe → exit 3; ativo → `usuário <id> está ativo; use admin user rotate <id>`, exit 4; Redis não sincronizou → key mostrada no stdout + aviso no stderr, exit 5 |
    | `admin user sync-cache <id>` | `user:<id>:status = <status>` | não existe → exit 3; Redis fora → exit 1 |

    O exit 2 vale para uso inválido: comando desconhecido ou ID que não é UUID.
- Code samples:
  ```sql
  -- migration goose: create_users_and_api_keys
  -- +goose Up
  CREATE TABLE users (
      id                uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
      status            text        NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'revoked')),
      created_at        timestamptz NOT NULL DEFAULT now(),
      status_changed_at timestamptz NOT NULL DEFAULT now()
  );

  CREATE TABLE api_keys (
      id         bigint      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
      user_id    uuid        NOT NULL REFERENCES users (id),
      key_hash   bytea       NOT NULL UNIQUE,          -- sha256 da key, 32 bytes
      created_at timestamptz NOT NULL DEFAULT now(),
      revoked_at timestamptz                           -- NULL = key em uso
  );

  -- no máximo 1 key ativa por usuário
  CREATE UNIQUE INDEX api_keys_one_active_per_user ON api_keys (user_id) WHERE revoked_at IS NULL;

  -- +goose Down
  DROP TABLE api_keys;
  DROP TABLE users;
  ```
  ```sql
  -- queries sqlc

  -- name: CreateUser :one
  INSERT INTO users DEFAULT VALUES RETURNING id;

  -- name: InsertAPIKey :exec
  INSERT INTO api_keys (user_id, key_hash) VALUES ($1, $2);

  -- name: GetUserForUpdate :one
  SELECT id, status FROM users WHERE id = $1 FOR UPDATE;

  -- name: SetUserStatus :exec
  UPDATE users SET status = $2, status_changed_at = now() WHERE id = $1;

  -- name: RevokeActiveKeys :exec
  UPDATE api_keys SET revoked_at = now() WHERE user_id = $1 AND revoked_at IS NULL;

  -- name: GetActiveUserIDByKeyHash :one
  SELECT u.id
  FROM api_keys k
  JOIN users u ON u.id = k.user_id
  WHERE k.key_hash = $1 AND k.revoked_at IS NULL AND u.status = 'active';

  -- name: GetUserStatus :one
  SELECT status FROM users WHERE id = $1;
  ```
  ```go
  // repository: wrapper de transação sobre o sqlc
  func (r *UserRepository) InTx(ctx context.Context, fn func(q *Queries) error) error {
      return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
          return fn(r.queries.WithTx(tx))
      })
  }
  ```
  ```go
  // service: gerador de API key
  const apiKeyPrefix = "usk_"

  func NewAPIKey() (raw string, hash []byte, err error) {
      b := make([]byte, 32) // 256 bits
      if _, err := rand.Read(b); err != nil { // crypto/rand
          return "", nil, fmt.Errorf("generate api key: %w", err)
      }
      raw = apiKeyPrefix + base64.RawURLEncoding.EncodeToString(b)
      return raw, HashAPIKey(raw), nil
  }

  // SHA-256 basta: a key tem alta entropia, e o hash sem salt deixa buscar a key pelo índice UNIQUE.
  func HashAPIKey(raw string) []byte {
      sum := sha256.Sum256([]byte(raw))
      return sum[:]
  }
  ```
  ```go
  // service: UserService.Create (AC1)
  func (s *UserService) Create(ctx context.Context) (CreatedUser, error) {
      raw, hash, err := NewAPIKey()
      if err != nil {
          return CreatedUser{}, err
      }
      var id uuid.UUID
      err = s.repo.InTx(ctx, func(q *repository.Queries) error {
          if id, err = q.CreateUser(ctx); err != nil {
              return err
          }
          return q.InsertAPIKey(ctx, repository.InsertAPIKeyParams{UserID: id, KeyHash: hash})
      })
      if err != nil {
          return CreatedUser{}, err
      }
      s.log.InfoContext(ctx, "admin.user.created", "user_id", id) // nunca loga a key
      return CreatedUser{ID: id, APIKey: raw}, nil
  }
  ```
  ```go
  // service: UserService.Revoke (AC3, AC4)
  func (s *UserService) Revoke(ctx context.Context, id uuid.UUID) (RevokeResult, error) {
      var already bool
      err := s.repo.InTx(ctx, func(q *repository.Queries) error {
          u, err := q.GetUserForUpdate(ctx, id)
          if errors.Is(err, pgx.ErrNoRows) {
              return ErrUserNotFound
          }
          if err != nil {
              return err
          }
          if UserStatus(u.Status) == StatusRevoked {
              already = true // idempotente: não muda o banco
              return nil
          }
          if err := q.SetUserStatus(ctx, repository.SetUserStatusParams{ID: id, Status: string(StatusRevoked)}); err != nil {
              return err
          }
          return q.RevokeActiveKeys(ctx, id) // a auth falha na hora
      })
      if err != nil {
          return RevokeResult{}, err
      }
      // Depois do commit: 1 escrita, sem percorrer links. Também regrava quando already = true.
      return RevokeResult{AlreadyRevoked: already, CacheSyncErr: s.syncStatus(ctx, id, StatusRevoked)}, nil
  }
  ```
  ```go
  // service: UserService.Rotate (AC5, AC6)
  func (s *UserService) Rotate(ctx context.Context, id uuid.UUID) (IssuedKey, error) {
      raw, hash, err := NewAPIKey()
      if err != nil {
          return IssuedKey{}, err
      }
      err = s.repo.InTx(ctx, func(q *repository.Queries) error {
          u, err := q.GetUserForUpdate(ctx, id)
          if errors.Is(err, pgx.ErrNoRows) {
              return ErrUserNotFound
          }
          if err != nil {
              return err
          }
          if UserStatus(u.Status) == StatusRevoked {
              return ErrUserRevoked // rollback: nada muda
          }
          if err := q.RevokeActiveKeys(ctx, id); err != nil { // key A inválida no commit
              return err
          }
          return q.InsertAPIKey(ctx, repository.InsertAPIKeyParams{UserID: id, KeyHash: hash})
      })
      if err != nil {
          return IssuedKey{}, err
      }
      // O status não muda e a auth não usa cache, então o Redis não é tocado.
      return IssuedKey{UserID: id, APIKey: raw}, nil
  }
  ```
  ```go
  // service: UserService.Reissue (AC7, AC8)
  func (s *UserService) Reissue(ctx context.Context, id uuid.UUID) (IssuedKey, error) {
      raw, hash, err := NewAPIKey()
      if err != nil {
          return IssuedKey{}, err
      }
      err = s.repo.InTx(ctx, func(q *repository.Queries) error {
          u, err := q.GetUserForUpdate(ctx, id)
          if errors.Is(err, pgx.ErrNoRows) {
              return ErrUserNotFound
          }
          if err != nil {
              return err
          }
          if UserStatus(u.Status) == StatusActive {
              return ErrUserActive
          }
          if err := q.SetUserStatus(ctx, repository.SetUserStatusParams{ID: id, Status: string(StatusActive)}); err != nil {
              return err
          }
          if err := q.RevokeActiveKeys(ctx, id); err != nil { // defensivo: o revoke já revogou
              return err
          }
          return q.InsertAPIKey(ctx, repository.InsertAPIKeyParams{UserID: id, KeyHash: hash})
      })
      if err != nil {
          return IssuedKey{}, err
      }
      // Os links não são tocados: deleted_at e expires_at continuam valendo (AC8).
      return IssuedKey{UserID: id, APIKey: raw, CacheSyncErr: s.syncStatus(ctx, id, StatusActive)}, nil
  }
  ```
  ```go
  // service: sincronização do status com retry curto (revoke, reissue, sync-cache)
  func (s *UserService) syncStatus(ctx context.Context, id uuid.UUID, st UserStatus) error {
      backoff := 100 * time.Millisecond
      var err error
      for attempt := 1; attempt <= 3; attempt++ {
          if err = s.status.SetUserStatus(ctx, id, st); err == nil {
              return nil
          }
          time.Sleep(backoff)
          backoff *= 2
      }
      s.log.ErrorContext(ctx, "admin.user.cache_sync_failed", "user_id", id, "status", st, "err", err)
      return fmt.Errorf("sync user status cache: %w", err)
  }

  func (s *UserService) SyncStatusCache(ctx context.Context, id uuid.UUID) (UserStatus, error) {
      st, err := s.repo.Queries().GetUserStatus(ctx, id)
      if errors.Is(err, pgx.ErrNoRows) {
          return "", ErrUserNotFound
      }
      if err != nil {
          return "", err
      }
      return UserStatus(st), s.syncStatus(ctx, id, UserStatus(st))
  }
  ```
  ```go
  // service: UserService.Authenticate (AC2, AC3, AC5). Sem cache: rotação e revogação valem na próxima requisição.
  func (s *UserService) Authenticate(ctx context.Context, rawKey string) (uuid.UUID, error) {
      if !strings.HasPrefix(rawKey, apiKeyPrefix) {
          return uuid.Nil, ErrUnauthorized // nem consulta o banco
      }
      id, err := s.repo.Queries().GetActiveUserIDByKeyHash(ctx, HashAPIKey(rawKey))
      if errors.Is(err, pgx.ErrNoRows) {
          return uuid.Nil, ErrUnauthorized
      }
      return id, err
  }
  ```
  ```go
  // cache: status do dono
  func UserStatusKey(id uuid.UUID) string { return "user:" + id.String() + ":status" }

  // CLI admin: escrita incondicional, sem TTL.
  func (c *UserStatusCache) SetUserStatus(ctx context.Context, id uuid.UUID, s service.UserStatus) error {
      return c.rdb.Set(ctx, UserStatusKey(id), string(s), 0).Err()
  }

  // Redirect (story 3), no preenchimento a partir do Postgres: nunca sobrescreve a escrita do admin.
  func (c *UserStatusCache) FillUserStatus(ctx context.Context, id uuid.UUID, s service.UserStatus) error {
      return c.rdb.SetNX(ctx, UserStatusKey(id), string(s), 0).Err()
  }
  ```
  ```go
  // handler: AuthMiddleware
  func AuthMiddleware(auth Authenticator, m *Metrics) func(http.Handler) http.Handler {
      return func(next http.Handler) http.Handler {
          return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
              raw, ok := bearerToken(r.Header.Get("Authorization"))
              if !ok {
                  m.AuthResult("missing")
                  writeUnauthorized(w) // ponto onde a story 9 consome rl:authfail:{ip}
                  return
              }
              id, err := auth.Authenticate(r.Context(), raw)
              switch {
              case errors.Is(err, service.ErrUnauthorized):
                  m.AuthResult("invalid")
                  writeUnauthorized(w)
                  return
              case err != nil:
                  m.AuthResult("error")
                  writeError(w, http.StatusServiceUnavailable, "service_unavailable", "serviço temporariamente indisponível")
                  return
              }
              m.AuthResult("ok")
              next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userIDKey{}, id)))
          })
      }
  }

  func bearerToken(h string) (string, bool) {
      const p = "bearer "
      if len(h) <= len(p) || !strings.EqualFold(h[:len(p)], p) {
          return "", false
      }
      tok := strings.TrimSpace(h[len(p):])
      return tok, tok != ""
  }

  func writeUnauthorized(w http.ResponseWriter) {
      w.Header().Set("WWW-Authenticate", "Bearer")
      writeError(w, http.StatusUnauthorized, "unauthorized", "API key inválida ou ausente")
  }

  // montagem no router chi
  r.Group(func(r chi.Router) {
      r.Use(handler.AuthMiddleware(userService, metrics))
      // rotas /links das stories 2, 5, 6 e 7
  })
  ```
  ```go
  // cmd/admin: dispatch do grupo user
  func runUser(ctx context.Context, svc *service.UserService, args []string, stdout, stderr io.Writer) int {
      if len(args) == 0 {
          return usage(stderr)
      }
      switch args[0] {
      case "create":
          u, err := svc.Create(ctx)
          if err != nil {
              return fail(stderr, err)
          }
          printKey(stdout, u.ID, u.APIKey)
          return exitOK
      case "revoke":
          id, ok := parseID(args, stderr)
          if !ok {
              return exitUsage
          }
          res, err := svc.Revoke(ctx, id)
          if err != nil {
              return fail(stderr, err)
          }
          if res.AlreadyRevoked {
              fmt.Fprintf(stdout, "usuário %s já estava revogado; nada mudou no banco\n", id)
          } else {
              fmt.Fprintf(stdout, "usuário %s revogado\n", id)
          }
          return cacheResult(stderr, id, res.CacheSyncErr)
      case "rotate", "reissue", "sync-cache":
          // mesmo padrão: parseID, chamada do service, printKey ou mensagem, cacheResult
      }
      return usage(stderr)
  }

  // fail traduz os erros do service para mensagem e exit code
  func fail(stderr io.Writer, err error) int {
      switch {
      case errors.Is(err, service.ErrUserNotFound):
          fmt.Fprintln(stderr, "usuário não encontrado")
          return exitNotFound // 3
      case errors.Is(err, service.ErrUserRevoked):
          fmt.Fprintln(stderr, "usuário está revogado; use admin user reissue <id>")
          return exitWrongState // 4
      case errors.Is(err, service.ErrUserActive):
          fmt.Fprintln(stderr, "usuário está ativo; use admin user rotate <id>")
          return exitWrongState // 4
      default:
          fmt.Fprintf(stderr, "erro: %v\n", err)
          return exitError // 1
      }
  }

  func cacheResult(stderr io.Writer, id uuid.UUID, err error) int {
      if err == nil {
          return exitOK
      }
      fmt.Fprintf(stderr, "banco alterado, mas o cache não foi sincronizado: rode admin user sync-cache %s\n", id)
      return exitCacheSync // 5
  }
  ```
- Data/schema:
  - **Tabela `users`:** `id uuid` (PK, `gen_random_uuid()`), `status text` (`active` | `revoked`, com CHECK), `created_at` e `status_changed_at`.
  - **Tabela `api_keys`:** `id bigint identity`, `user_id uuid` (FK para `users`), `key_hash bytea UNIQUE`, `created_at` e `revoked_at`. Keys antigas nunca são apagadas, seguindo a regra "sem remoção física". O índice único parcial `(user_id) WHERE revoked_at IS NULL` garante no máximo 1 key ativa por usuário.
  - **Override de tipo no sqlc:** `uuid` vira `github.com/google/uuid.UUID`. É dependência nova, usada também por `links.owner_id`.
  - **Esta migration é a primeira do projeto.** A tabela `links` (story 2) referencia `users(id)` por `owner_id`, então tem de vir depois.
  - **Redis:** `user:{id}:status` guarda `active` | `revoked`, sem TTL. O CLI escreve com SET e o redirect preenche com SET NX. Se a chave sumir (eviction ou flush), o redirect consulta o Postgres, e o resultado continua correto.
  - **Env lida pelo CLI e pela API:** `DATABASE_URL` e `REDIS_URL`.
- Error handling:
  - **Usuário inexistente:** `ErrUserNotFound`, exit 3 (AC6 e todos os comandos que recebem ID).
  - **Rotacionar usuário revogado:** `ErrUserRevoked`, rollback, exit 4 com instrução de `reissue` (AC6).
  - **Reemitir usuário ativo:** `ErrUserActive`, rollback, exit 4 com instrução de `rotate`.
  - **Revogar usuário já revogado:** sucesso idempotente, exit 0, e o status é regravado no Redis.
  - **Redis falha depois do commit:** o service devolve o resultado com `CacheSyncErr`, e o CLI sai com exit 5 e a instrução de `sync-cache`. No `reissue`, a key nova já foi mostrada no stdout antes do aviso, então ela não se perde. Enquanto não houver sync:
    - um `revoke` não sincronizado deixa os links redirecionando, mas a API já está negada (a auth não usa cache);
    - um `reissue` não sincronizado deixa os links em 404, o lado seguro.
  - **Postgres indisponível:** no CLI, exit 1 sem nenhuma mudança. Na API, `503 service_unavailable`, nunca um `401` falso.
  - **Key sem o prefixo `usk_` ou header malformado:** `401` sem consultar o banco.
  - **Colisão de `key_hash`:** com 256 bits ela é impossível na prática. Se acontecer, a violação de UNIQUE vira erro genérico (exit 1), e o admin roda o comando de novo.
- Dependencies/integration points:
  - **Story 3 (redirect)** precisa:
    - ler `link:{code}` (com `owner_id`) e `user:{owner_id}:status` e responder `404` quando o status for `revoked`, antes de avaliar a expiração (AC4, AC8);
    - no miss da chave de status, ler `users.status` no Postgres e preencher com `FillUserStatus` (SET NX), nunca com SET;
    - com o Redis fora, fazer a consulta de fallback no Postgres com JOIN em `users.status`.
  - **Stories 2, 5, 6 e 7** montam as rotas `/links` dentro do grupo com `AuthMiddleware` e leem o dono com `UserIDFromContext`.
  - **Story 9:**
    - o limite `rl:authfail:{ip}` entra nos dois ramos de `writeUnauthorized` do `AuthMiddleware` (ausente e inválida);
    - o limite `rl:create:{user_id}` usa o `user_id` que vem do contexto.
  - **Story 8** reusa o mesmo binário `cmd/admin`. Esta story define o dispatch de nível superior (`admin <grupo> <comando>`), os exit codes 0 a 5 e a conexão com Postgres e Redis. A story 8 adiciona o grupo `link`.
- Non-functional requirements:
  - **Custo da auth:** 1 query por requisição na API do dono, por índice UNIQUE em `key_hash`. A API do dono não tem meta de latência, e o redirect não passa pela auth. Não há cache de auth, de propósito: assim, rotação e revogação valem na requisição seguinte em todas as instâncias, sem invalidação extra. O baseline também proíbe cache local.
  - **Custo da revogação:** O(1) no Redis, qualquer que seja o número de links do usuário.
  - **Concorrência:** o `SELECT ... FOR UPDATE` serializa comandos simultâneos no mesmo usuário (por exemplo, `rotate` contra `revoke`). O índice único parcial impede duas keys ativas.
  - **Hash:** SHA-256, e não bcrypt/argon2. A key tem 256 bits de entropia, então hash lento não ganha nada e impediria a busca indexada.
- Observability:
  - **Eventos de auditoria do CLI:** slog JSON no stderr, todos com `user_id`, nunca a key. São `admin.user.created`, `admin.user.revoked` (com `already_revoked`), `admin.user.rotated`, `admin.user.reissued`, `admin.user.cache_synced` e `admin.user.cache_sync_failed` (nível ERROR).
  - **Métrica da API:** `shortener_auth_requests_total{result="ok|missing|invalid|error"}`. Falha de auth não gera uma linha de log por requisição, para não lotar o log sob brute-force. A métrica e o rate limit da story 9 cobrem esse caso. `result="error"` também gera log ERROR com a causa.
- Security/permissions:
  - **Quem pode operar o CLI admin:** quem tem `DATABASE_URL` e `REDIS_URL`. Não existe endpoint HTTP de admin.
  - **Geração da key:** `crypto/rand`, 32 bytes. A key aparece só no stdout de `create`, `rotate` e `reissue`, nunca em log, métrica ou banco. O banco guarda só o SHA-256, então a key não pode ser consultada de novo (AC1).
  - **Resposta de auth negada:** `401` uniforme para key ausente, desconhecida, rotacionada ou de usuário revogado. Isso evita revelar o estado da conta.
  - **Logs de requisição:** o middleware de log das requisições deve omitir o header `Authorization`.
  - **Prefixo `usk_`:** permite que secret scanners (por exemplo, GitHub secret scanning com padrão customizado) detectem keys vazadas.
