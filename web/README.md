# Mini App

Клиент для чаепитий и каталога. Открывается из личного меню Telegram-бота. Вход доступен только с подписанным `Telegram.WebApp.initData`; токен API хранится в памяти вкладки.

```bash
mise exec -- npm ci
mise exec -- npm run dev
mise exec -- npm run check
```

Vite направляет `/api` в локальный Go-сервис на `127.0.0.1:8080`. Без Telegram-контекста клиент показывает объяснение вместо тестового входа. Production-сборка находится в `dist/` и не входит в Git.
