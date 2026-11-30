# Puernetes

Каркас сервиса для Telegram-бота командных чаепитий. Сейчас реализован **этап 0**: HTTP health checks, подключение PostgreSQL, явная команда миграций и локальная инфраструктура. Telegram, чаепития и уведомления пока не работают; дорожная карта — в [плане](docs/DEVELOPMENT_PLAN.md).

## Локальный запуск

Нужны [mise](https://mise.jdx.dev/), Docker с работающим daemon, `docker-compose`, `jq` для интеграционных тестов и доступ к сети при первой установке инструментов и Go-модулей.

```bash
cp .env.example .env
mise trust
mise install
mise run dev
```

`mise run dev` поднимает PostgreSQL, применяет миграции и запускает сервис. Отдельно: `mise run db-up`, `mise run migrate`, `mise run test`, `mise run test-integration`, `mise run lint`, `mise run build`, `mise run check`. Цели `make` с теми же именами вызывают задачи mise. Нужна другая БД — задайте `DATABASE_URL` в окружении; `.env` не храните в Git.

```bash
curl -fsS http://127.0.0.1:8080/healthz
curl -fsS http://127.0.0.1:8080/readyz
```

`/healthz` означает, что HTTP-процесс отвечает. `/readyz` возвращает 503, если PostgreSQL недоступен. Команда `migrate` идемпотентна и **не** вызывается при обычном старте контейнера. На этапе 0 она создаёт только служебную таблицу версий Goose; бизнес-схема появится на этапе 1.

## Конфигурация

`DATABASE_URL` обязателен. `HTTP_ADDR` по умолчанию `:8080`, `DEFAULT_TIMEZONE` — `Europe/Moscow`, `LOG_LEVEL` — `info`. В `.env.example` приведены безопасные значения для изолированной локальной разработки. `APP_DATABASE_URL` используется только Compose-приложением: в нём имя хоста БД — `db`. Переменные Telegram зарезервированы в спецификации для этапа 1 и сейчас не активируют бота.

Production-шаблон Compose запускается профилем `production`; прежде чем использовать его на VM, задайте отдельные секреты и пройдите [runbook](docs/runbooks/deploy.md). PostgreSQL и HTTP опубликованы только на loopback интерфейсе VM. Внешний HTTPS proxy понадобится при webhook, но polling его не требует.

## Разработка

`mise.toml` — источник версий инструментов и команд. `mise run lint` проверяет форматирование и `.golangci.yml`, включая код с тегом `integration`. Интеграционные тесты находятся в `tests/integration` и запускаются отдельно через `mise run test-integration`. CI запускает `mise run check`, включая `go test -race ./...` и PostgreSQL через Testcontainers. На Lima задача отключает Ryuk из-за несовместимого bind mount сокета; тест удаляет свой контейнер через cleanup. Реальные Telegram токены и рабочие чаты для CI не нужны. Не выполняйте smoke tests в рабочей группе.
