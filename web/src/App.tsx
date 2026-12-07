import type {FormEvent, ReactNode} from "react";
import {useCallback, useEffect, useRef, useState} from "react";
import type {Poll, Proposal, Recipe, Session, Tea, Workspace} from "./api";
import {Api, ApiError, authenticate} from "./api";

type Screen = "home" | "schedule" | "catalog" | "choice" | "settings";
type Feed<T> = { data: T | null; error: string; loading: boolean; refresh: () => void };

function useFeed<T>(load: () => Promise<T>): Feed<T> {
    const [data, setData] = useState<T | null>(null);
    const [error, setError] = useState("");
    const [loading, setLoading] = useState(true);
    const [revision, setRevision] = useState(0);
    useEffect(() => {
        let active = true;
        setLoading(true);
        setError("");
        void load().then((value) => {
            if (active) setData(value);
        }).catch((failure: unknown) => {
            if (active) setError(messageOf(failure));
        }).finally(() => {
            if (active) setLoading(false);
        });
        return () => {
            active = false;
        };
    }, [load, revision]);
    return {data, error, loading, refresh: () => setRevision((value) => value + 1)};
}

function messageOf(failure: unknown): string {
    if (failure instanceof ApiError && failure.status === 409) return "Данные изменились. Обновите список и повторите действие.";
    return failure instanceof Error ? failure.message : "Не удалось выполнить действие. Повторите попытку.";
}

function FeedState<T>({feed, empty, children}: {
    feed: Feed<T[]>;
    empty: string;
    children: (data: T[]) => ReactNode
}): ReactNode {
    if (feed.loading && feed.data === null) return <p className="hint" role="status">Загружаем…</p>;
    if (feed.error) return <div className="notice" role="alert"><p>{feed.error}</p>
        <button onClick={feed.refresh}>Повторить</button>
    </div>;
    if (!feed.data?.length) return <p className="hint">{empty}</p>;
    return children(feed.data);
}

export function App({initData}: { initData: string }): ReactNode {
    const [api, setApi] = useState<Api | null>(null);
    const [authError, setAuthError] = useState("");
    const [screen, setScreen] = useState<Screen>("home");
    const [workspaceID, setWorkspaceID] = useState("");
    const [workspaces, setWorkspaces] = useState<Workspace[]>([]);
    const headingRef = useRef<HTMLHeadingElement>(null);

    useEffect(() => {
        let active = true;
        void authenticate(initData).then(async (authenticated) => {
            const groups = await authenticated.workspaces();
            if (!active) return;
            setApi(authenticated);
            setWorkspaces(groups);
            setWorkspaceID(groups[0]?.id ?? "");
        }).catch((failure: unknown) => {
            if (active) setAuthError(messageOf(failure));
        });
        return () => {
            active = false;
        };
    }, [initData]);

    useEffect(() => {
        const title = titles[screen];
        document.title = `${title} — Пуэр-бот`;
        headingRef.current?.focus();
    }, [screen, workspaceID]);

    if (authError) return <main className="launch"><h1>Пуэр-бот</h1><p role="alert">{authError}</p></main>;
    if (!api) return <main className="launch"><h1>Пуэр-бот</h1><p role="status">Проверяем вход…</p></main>;
    if (!workspaces.length) return <main className="launch"><h1>Пуэр-бот</h1><p>Доступных групп пока нет. Напишите боту
        в нужной группе и откройте приложение снова.</p></main>;

    return <>
        <a className="skip-link" href="#main">Перейти к содержимому</a>
        <header className="app-header">
            <div className="brand"><span className="brand-mark" aria-hidden="true">茶</span><span>Пуэр-бот</span></div>
            <p className="group-name">{workspaces.find((group) => group.id === workspaceID)?.title || "Группа"}</p>
        </header>
        <main id="main" className="app-main">
            <h1 id="view-heading" ref={headingRef} tabIndex={-1}>{titles[screen]}</h1>
            {screen === "home" && <Home key={workspaceID} api={api} workspaceID={workspaceID}/>}
            {screen === "schedule" && <ScheduleView key={workspaceID} api={api} workspaceID={workspaceID}/>}
            {screen === "catalog" && <CatalogView key={workspaceID} api={api} workspaceID={workspaceID}/>}
            {screen === "choice" && <ChoiceView key={workspaceID} api={api} workspaceID={workspaceID}/>}
            {screen === "settings" &&
                <SettingsView workspaces={workspaces} workspaceID={workspaceID} onSelect={setWorkspaceID}/>}
        </main>
        <nav className="bottom-nav" aria-label="Разделы">
            {navigation.map(({id, label, icon}) => <button key={id} type="button"
                                                           className={screen === id ? "active" : ""}
                                                           aria-current={screen === id ? "page" : undefined}
                                                           onClick={() => setScreen(id)}><span
                aria-hidden="true">{icon}</span><span>{label}</span></button>)}
        </nav>
    </>;
}

const titles: Record<Screen, string> = {
    home: "Чаепития", schedule: "Расписание", catalog: "Чайная полка", choice: "Что заварим?", settings: "Настройки",
};
const navigation: { id: Screen; label: string; icon: string }[] = [
    {id: "home", label: "Сейчас", icon: "◉"}, {id: "schedule", label: "Планы", icon: "▦"},
    {id: "catalog", label: "Чай", icon: "◈"}, {id: "choice", label: "Выбор", icon: "✦"},
    {id: "settings", label: "Моё", icon: "☷"},
];

function Home({api, workspaceID}: { api: Api; workspaceID: string }): ReactNode {
    const load = useCallback(() => api.sessions(workspaceID), [api, workspaceID]);
    const feed = useFeed(load);
    const teas = useFeed(useCallback(() => api.teas(workspaceID, "", true), [api, workspaceID]));
    const [title, setTitle] = useState("");
    const [message, setMessage] = useState("");
    const [busy, setBusy] = useState(false);

    async function create(event: FormEvent<HTMLFormElement>): Promise<void> {
        event.preventDefault();
        if (!title.trim()) {
            setMessage("Напишите название чая или встречи.");
            return;
        }
        setBusy(true);
        setMessage("");
        try {
            await api.createSession(workspaceID, title.trim());
            setTitle("");
            feed.refresh();
            setMessage("Чаепитие создано.");
        } catch (failure) {
            setMessage(messageOf(failure));
        } finally {
            setBusy(false);
        }
    }

    async function participate(session: Session, status: NonNullable<Session["rsvp"]>): Promise<void> {
        setBusy(true);
        setMessage("");
        try {
            await api.participate(workspaceID, session, status);
            feed.refresh();
            setMessage("Ответ сохранён.");
        } catch (failure) {
            setMessage(messageOf(failure));
            if (failure instanceof ApiError && failure.status === 409) feed.refresh();
        } finally {
            setBusy(false);
        }
    }

    async function selectTea(session: Session, teaID: string): Promise<void> {
        if (!teaID) return;
        setBusy(true);
        setMessage("");
        try {
            await api.selectTea(workspaceID, session, teaID);
            feed.refresh();
            setMessage("Чай выбран для чаепития.");
        } catch (failure) {
            setMessage(messageOf(failure));
            if (failure instanceof ApiError && failure.status === 409) feed.refresh();
        } finally {
            setBusy(false);
        }
    }

    return <>
        <p className="lead">Собраться на чай можно за одно действие.</p>
        <form className="start-form" onSubmit={(event) => void create(event)}>
            <label htmlFor="tea-title">Что завариваем?</label>
            <div className="form-row"><input id="tea-title" value={title}
                                             onChange={(event) => setTitle(event.target.value)}
                                             maxLength={80} placeholder="Шу пуэр"/>
                <button disabled={busy} type="submit">Начать чай</button>
            </div>
        </form>
        <p className="feedback" role="status">{message}</p>
        <div className="section-heading"><h2>Текущие</h2>
            <button className="text-button" onClick={feed.refresh}>Обновить</button>
        </div>
        <FeedState feed={feed} empty="Сейчас нет активных чаепитий. Можно начать своё.">{(sessions) =>
            <ul className="stack">{sessions.map((session) => <li className="session" key={session.id}>
                <div className="session-top"><h3>{session.title}</h3><span
                    className="state">{statusLabel(session.status)}</span></div>
                {session.plannedAt && <p className="meta">{formatDate(session.plannedAt)}</p>}
                {session.canManage && session.status !== "COMPLETED" && session.status !== "CANCELED" &&
                    <label className="select-label">Чай из каталога
                        <select value={session.teaItemID || ""} disabled={busy || teas.loading || !teas.data?.length}
                                onChange={(event) => void selectTea(session, event.target.value)}>
                            <option value="">Выберите доступный чай</option>
                            {teas.data?.map((tea) => <option key={tea.id} value={tea.id}>{tea.name}</option>)}
                        </select>
                    </label>}
                {session.status !== "COMPLETED" && session.status !== "CANCELED" &&
                    <div className="action-grid" aria-label={`Ваш ответ для ${session.title}`}>
                        {(["GOING", "LATER", "SAVE_CUP", "SKIP"] as const).map((status) =>
                            <button key={status} type="button" className={session.rsvp === status ? "selected" : ""}
                                    aria-pressed={session.rsvp === status} disabled={busy}
                                    onClick={() => void participate(session, status)}>{rsvpLabel(status)}</button>)}
                        {session.rsvp && session.rsvp !== "NONE" && <button type="button" disabled={busy}
                                                                            onClick={() => void participate(session, "NONE")}>Отменить
                            ответ</button>}
                    </div>}
            </li>)}</ul>}</FeedState>
    </>;
}

function ScheduleView({api, workspaceID}: { api: Api; workspaceID: string }): ReactNode {
    const load = useCallback(() => api.schedules(workspaceID), [api, workspaceID]);
    const feed = useFeed(load);
    return <><p className="lead">Ближайшие встречи вашей группы.</p>
        <div className="section-heading"><h2>План</h2>
            <button className="text-button" onClick={feed.refresh}>Обновить</button>
        </div>
        <FeedState feed={feed} empty="Запланированных встреч нет.">{(items) => <ul className="stack">
            {items.map((item) => <li className="list-row" key={item.id}>
                <div><h3>{item.title}</h3><p
                    className="meta">{item.plannedAt ? formatDate(item.plannedAt) : "Время уточняется"}</p></div>
                <span className="state">{statusLabel(item.status)}</span></li>)}
        </ul>}</FeedState></>;
}

function CatalogView({api, workspaceID}: { api: Api; workspaceID: string }): ReactNode {
    const [search, setSearch] = useState("");
    const [query, setQuery] = useState("");
    const [availableOnly, setAvailableOnly] = useState(true);
    const [selected, setSelected] = useState<Tea | null>(null);
    const load = useCallback(() => api.teas(workspaceID, query, availableOnly), [api, workspaceID, query, availableOnly]);
    const feed = useFeed(load);
    return <>
        <p className="lead">Чаи, которые есть у группы. Наличие подтверждает редактор каталога.</p>
        <form className="search-form" onSubmit={(event) => {
            event.preventDefault();
            setQuery(search.trim());
        }}>
            <label htmlFor="tea-search">Поиск по названию или категории</label>
            <div className="form-row"><input id="tea-search" value={search}
                                             onChange={(event) => setSearch(event.target.value)}
                                             placeholder="Например, габа"/>
                <button type="submit">Найти</button>
            </div>
        </form>
        <label className="check"><input type="checkbox" checked={availableOnly}
                                        onChange={(event) => setAvailableOnly(event.target.checked)}/> Только в наличии</label>
        <div className="section-heading"><h2>Каталог</h2>
            <button className="text-button" onClick={feed.refresh}>Обновить</button>
        </div>
        <FeedState feed={feed} empty="Чаи не найдены. Измените поиск или фильтр.">{(items) => <ul className="stack">
            {items.map((tea) => <li key={tea.id}>
                <button className="tea-row" onClick={() => setSelected(tea)}>
                    <span><strong>{tea.name}</strong><small>{tea.category || "Категория не указана"}</small></span>
                    <span className="availability">{tea.status === "AVAILABLE" ? "Есть" : "Нет в наличии"}</span>
                </button>
            </li>)}
        </ul>}</FeedState>
        {selected && <TeaDetail key={selected.id} api={api} workspaceID={workspaceID} tea={selected}
                                onClose={() => setSelected(null)}/>}
    </>;
}

function TeaDetail({api, workspaceID, tea, onClose}: {
    api: Api;
    workspaceID: string;
    tea: Tea;
    onClose: () => void
}): ReactNode {
    const load = useCallback(() => api.recipes(workspaceID, tea.id), [api, workspaceID, tea.id]);
    const feed = useFeed(load);
    return <section className="detail" aria-labelledby="tea-detail-title">
        <div className="section-heading"><h2 id="tea-detail-title">{tea.name}</h2>
            <button className="text-button" onClick={onClose}>Закрыть</button>
        </div>
        <p className="meta">{tea.category || "Категория не указана"} · {tea.status === "AVAILABLE" ? "В наличии" : "Нет в наличии"}</p>
        <h3>Рецепты</h3>
        <FeedState feed={feed} empty="Рецептов пока нет.">{(recipes: Recipe[]) => <ul className="recipe-list">
            {recipes.map((recipe) => <li key={recipe.id}>
                <strong>{recipe.scope === "PERSONAL" ? "Личный рецепт" : "Общий рецепт"}</strong>
                <p>{recipe.waterTempC} °C · {recipe.massMilligrams / 1000} г на {recipe.volumeML} мл
                    · {recipe.format}</p>
                <p>Проливы: {recipe.infusionSeconds.join(", ")} с</p>{recipe.notes && <p>{recipe.notes}</p>}
            </li>)}
        </ul>}</FeedState>
    </section>;
}

function ChoiceView({api, workspaceID}: { api: Api; workspaceID: string }): ReactNode {
    const polls = useFeed(useCallback(() => api.polls(workspaceID), [api, workspaceID]));
    const proposals = useFeed(useCallback(() => api.proposals(workspaceID), [api, workspaceID]));
    const [category, setCategory] = useState("");
    const [proposedTitle, setProposedTitle] = useState("");
    const [random, setRandom] = useState("");
    const [message, setMessage] = useState("");
    const [busy, setBusy] = useState(false);

    async function vote(poll: Poll, position: number): Promise<void> {
        setBusy(true);
        setMessage("");
        try {
            await api.vote(workspaceID, poll, position);
            polls.refresh();
            setMessage("Голос сохранён.");
        } catch (failure) {
            setMessage(messageOf(failure));
            if (failure instanceof ApiError && failure.status === 409) polls.refresh();
        } finally {
            setBusy(false);
        }
    }

    async function chooseRandom(event: FormEvent<HTMLFormElement>): Promise<void> {
        event.preventDefault();
        setBusy(true);
        setMessage("");
        try {
            const result = await api.random(workspaceID, category.trim());
            setRandom(result.item.name);
        } catch (failure) {
            setMessage(messageOf(failure));
        } finally {
            setBusy(false);
        }
    }

    async function propose(event: FormEvent<HTMLFormElement>): Promise<void> {
        event.preventDefault();
        if (!proposedTitle.trim()) {
            setMessage("Напишите название чая.");
            return;
        }
        setBusy(true);
        setMessage("");
        try {
            await api.propose(workspaceID, proposedTitle.trim());
            setProposedTitle("");
            proposals.refresh();
            setMessage("Чай предложен.");
        } catch (failure) {
            setMessage(messageOf(failure));
        } finally {
            setBusy(false);
        }
    }

    return <>
        <p className="lead">Выбираем вместе; результат не запускает чаепитие сам.</p>
        <p className="feedback" role="status">{message}</p>
        <section className="choice-panel"><h2>Рулетка</h2>
            <form onSubmit={(event) => void chooseRandom(event)}><label htmlFor="category">Категория, если нужна</label>
                <div className="form-row"><input id="category" value={category}
                                                 onChange={(event) => setCategory(event.target.value)}
                                                 placeholder="Любая категория"/>
                    <button disabled={busy} type="submit">Выбрать чай</button>
                </div>
            </form>
            {random && <p className="result" role="status">Попробуйте: <strong>{random}</strong></p>}
        </section>
        <section>
            <div className="section-heading"><h2>Голосования</h2>
                <button className="text-button" onClick={polls.refresh}>Обновить</button>
            </div>
            <FeedState feed={polls} empty="Открытых голосований пока нет.">{(items) => <ul className="stack">
                {items.map((poll) => <li className="poll" key={poll.id}><h3>Что заварим?</h3>
                    <p className="meta">{poll.status === "OPEN" ? `До ${formatDate(poll.closesAt)}` : "Голосование закрыто"}</p>
                    <ul className="option-list">{poll.options.map((option) => <li key={option.position}>
                        <button type="button" disabled={busy || poll.status !== "OPEN"}
                                aria-pressed={poll.votedPosition === option.position}
                                onClick={() => void vote(poll, option.position)}>{option.title}<span>{option.votes}</span>
                        </button>
                    </li>)}</ul>
                    {poll.status === "CLOSED" &&
                        <p className="result">{poll.winnerPosition === null ? "Победителя нет или ничья." :
                            `Выбран: ${poll.options.find((option) => option.position === poll.winnerPosition)?.title || "чай"}`}</p>}
                </li>)}
            </ul>}</FeedState></section>
        <section>
            <div className="section-heading"><h2>Предложения</h2>
                <button className="text-button" onClick={proposals.refresh}>Обновить</button>
            </div>
            <FeedState feed={proposals} empty="Пока никто не предложил чай.">{(items: Proposal[]) => <ul
                className="stack">
                {items.map((item) => <li className="list-row" key={item.id}>
                    <strong>{item.title}</strong><span>{item.votes} голосов</span></li>)}
            </ul>}</FeedState>
            <form className="start-form" onSubmit={(event) => void propose(event)}><label htmlFor="proposal-title">Предложить
                чай</label>
                <div className="form-row"><input id="proposal-title" value={proposedTitle}
                                                 onChange={(event) => setProposedTitle(event.target.value)}
                                                 maxLength={160} placeholder="Название чая"/>
                    <button disabled={busy} type="submit">Предложить</button>
                </div>
            </form>
        </section>
    </>;
}

function SettingsView({workspaces, workspaceID, onSelect}: {
    workspaces: Workspace[]; workspaceID: string; onSelect: (id: string) => void;
}): ReactNode {
    return <><p className="lead">Показываем данные только выбранной группы.</p>
        <label className="select-label" htmlFor="workspace-select">Группа</label>
        <select id="workspace-select" value={workspaceID} onChange={(event) => onSelect(event.target.value)}>
            {workspaces.map((group) => <option key={group.id}
                                               value={group.id}>{group.title || "Без названия"}</option>)}
        </select>
        <div className="notice"><h2>Личные уведомления</h2><p>Включайте их в личном чате бота командой /settings. Без
            вашего выбора бот не пишет в личные сообщения.</p></div>
    </>;
}

function statusLabel(status: string): string {
    return ({
        PLANNED: "Запланировано", PREPARING: "Готовим", BREWING: "Завариваем", READY: "Готово",
        COMPLETED: "Завершено", CANCELED: "Отменено"
    } as Record<string, string>)[status] || status;
}

function rsvpLabel(status: "GOING" | "LATER" | "SAVE_CUP" | "SKIP"): string {
    return {GOING: "Иду", LATER: "Позже", SAVE_CUP: "Оставьте кружку", SKIP: "Пропущу"}[status];
}

function formatDate(value: string): string {
    const date = new Date(value);
    return Number.isNaN(date.getTime()) ? value : new Intl.DateTimeFormat("ru-RU", {
        day: "numeric", month: "short", hour: "2-digit", minute: "2-digit",
    }).format(date);
}
