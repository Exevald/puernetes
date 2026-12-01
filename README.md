# Puernetes

Сервис для Telegram-бота командных чаепитий. Реализованы базовая инфраструктура и программная часть **этапа 1**: Telegram updates, профиль участника, разрешённые группы, команды и добровольное включение DM. Чаепития ещё не реализованы; дорожная карта — в [плане](docs/DEVELOPMENT_PLAN.md).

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

`/healthz` означает, что HTTP-процесс отвечает. `/readyz` возвращает 503, если PostgreSQL недоступен. Команда `migrate` идемпотентна и **не** вызывается при обычном старте контейнера. Шесть миграций этапа 1 создают `workspace`, `app_user`, `membership`, `telegram_chat_alias`, `telegram_update` и `telegram_outbound` — по одной таблице на миграцию.

## Конфигурация

`DATABASE_URL` обязателен. `HTTP_ADDR` по умолчанию `:8080`, `DEFAULT_TIMEZONE` — `Europe/Moscow`, `LOG_LEVEL` — `info`. В `.env.example` приведены безопасные значения для изолированной локальной разработки. `APP_DATABASE_URL` используется только Compose-приложением: в нём имя хоста БД — `db`.

Telegram по умолчанию выключен (`TELEGRAM_MODE=off`). Для отдельного тестового бота задайте `TELEGRAM_BOT_TOKEN`, `TELEGRAM_MODE=polling`, `ALLOWED_CHAT_IDS` (список signed chat IDs через запятую) и `BOOTSTRAP_ADMINS` (пары `chat_id:user_id` через запятую). Для каждой разрешённой группы нужен явно назначенный администратор; `/start` не выдаёт роль. Бот запоминает участника после его сообщения в разрешённой группе или события `chat_member`. В личном чате `/start` и `/settings` показывают доступные группы и кнопки включения/выключения DM; включение не отправляет массовые уведомления. `/help` работает без ИИ. Другие группы игнорируются. Бот не получает полный список участников Telegram-группы.

Альтернативный режим `TELEGRAM_MODE=webhook` требует `TELEGRAM_WEBHOOK_SECRET` и HTTPS reverse proxy на `POST /telegram/webhook`. Зарегистрируйте webhook у Telegram отдельно, с тем же secret token; приложение само его не регистрирует. Polling откажется стартовать при уже активном webhook. Не запускайте оба режима одновременно с одним токеном. Для обычных сообщений в будущем автономном сценарии владелец должен вручную отключить Privacy Mode через BotFather и сообщить группе о правилах обработки. Эти действия и реальный smoke test выполняются только с разрешённым тестовым ботом и тестовой группой.

Production-шаблон Compose запускается профилем `production`; прежде чем использовать его на VM, задайте отдельные секреты и пройдите [runbook](docs/runbooks/deploy.md). PostgreSQL и HTTP опубликованы только на loopback интерфейсе VM. Внешний HTTPS proxy понадобится при webhook, но polling его не требует.

## Разработка

`mise.toml` — источник версий инструментов и команд. `mise run lint` проверяет форматирование и `.golangci.yml`, включая код с тегом `integration`. Интеграционные тесты находятся в `tests/integration` и запускаются отдельно через `mise run test-integration`. CI запускает `mise run check`, включая `go test -race ./...` и PostgreSQL через Testcontainers. На Lima задача отключает Ryuk из-за несовместимого bind mount сокета; тест удаляет свой контейнер через cleanup. Реальные Telegram токены и рабочие чаты для CI не нужны. Не выполняйте smoke tests в рабочей группе.

Smoke test 01.12.2026 в отдельной тестовой группе подтвердил polling, ответы на групповые `/help` и `/start`, личный `/start` и отправку карточки настроек. `dm_opt_in` остался выключенным. Bot API сообщил `can_read_all_group_messages=false`; обработка обычных сообщений для будущего автономного сценария пока не подтверждена. Временный процесс бота после проверки остановлен.

Текущая [архитектурная граница identity](docs/adr/004-identity-boundaries.md): сценарии в `internal/identity/app`, SQL в `internal/adapters/postgres`, Bot API в `internal/adapters/telegram`. Доменная модель добавляется вместе с бизнес-инвариантами; текущие команды в ней не нуждаются. Старую локальную БД с объединённой `00002` не мигрируйте новым набором файлов: создайте отдельную пустую БД, переключите на неё `DATABASE_URL` и `APP_DATABASE_URL`, затем выполните `mise run migrate`. Так старая БД и её данные сохранятся. Для свежей БД и CI дополнительных действий нет.
