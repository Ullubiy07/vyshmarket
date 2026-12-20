"use strict";

const $ = id => document.getElementById(id);
const statusNames = {
    NEW: "В обработке",
    FINISHED: "Оплачен",
    CANCELLED: "Отменён",
};
const reasons = {
    account_not_found: "Счёт отсутствует",
    insufficient_funds: "Недостаточно средств",
};
const errorNames = {
    "account already exists": "Счёт уже существует.",
    "account not found": "Счёт не найден.",
    "balance limit exceeded": "Превышен допустимый баланс.",
    "order not found": "Заказ не найден.",
    "service unavailable": "Сервис временно недоступен. Попробуйте ещё раз.",
};
const moneyFormat = new Intl.NumberFormat("ru-RU");
const dateFormat = new Intl.DateTimeFormat("ru-RU", {
    dateStyle: "medium",
    timeStyle: "short",
});
const dialog = $("order-dialog");

let session;
let selectedOrder = null;

class APIError extends Error {
    constructor(status, message) {
        super(message);
        this.status = status;
    }
}

async function api(userId, method, path, body) {
    const headers = {"X-User-ID": userId};
    const options = {method, headers, signal: AbortSignal.timeout(12000)};
    if (body !== undefined) {
        headers["Content-Type"] = "application/json";
        options.body = JSON.stringify(body);
    }
    const response = await fetch(path, options);
    const value = await response.json();
    if (!response.ok) {
        throw new APIError(response.status, value.error || "Ошибка сервера");
    }
    return value;
}

function errorMessage(error) {
    return errorNames[error.message] || (error instanceof APIError
        ? `Ошибка запроса (${error.status}): ${error.message}`
        : "Не удалось связаться с сервером. Попробуйте ещё раз.");
}

function parseAmount(value) {
    const normalized = value.trim().replace(/\s/g, "").replace(",", ".");
    if (!/^\d+(\.\d{1,2})?$/.test(normalized)) {
        throw new Error("Введите сумму в рублях с точностью до двух знаков после запятой.");
    }
    const [rubles, fraction = ""] = normalized.split(".");
    const amount = BigInt(rubles) * 100n + BigInt(fraction.padEnd(2, "0"));
    if (amount <= 0n || amount > 9000000000000000n) {
        throw new Error("Сумма должна быть положительной и не превышать допустимый лимит.");
    }
    return Number(amount);
}

function formatMoney(amount) {
    const kopecks = BigInt(amount);
    const rubles = moneyFormat.format(kopecks / 100n);
    const fraction = String(kopecks % 100n).padStart(2, "0");
    return `${rubles},${fraction} ₽`;
}

function element(tag, text, className) {
    const node = document.createElement(tag);
    if (text !== undefined) node.textContent = text;
    if (className) node.className = className;
    return node;
}

function statusBadge(order) {
    return element("span", statusNames[order.status] || order.status, `status ${order.status}`);
}

function notice(message, isError = false) {
    const box = $("notice");
    box.textContent = message;
    box.classList.toggle("error", isError);
    box.hidden = !message;
}

function renderAccount(target) {
    const account = target.account;
    $("balance").textContent = account ? formatMoney(account.balance) : "—";
    let caption = "Загружаем состояние счёта";
    if (account) caption = `Счёт пользователя ${target.userId}`;
    if (account === null) caption = "Откройте счёт, чтобы пополнять баланс и оплачивать заказы.";
    if (target.balanceError) caption = target.balanceError;
    $("account-status").textContent = caption;
    $("create-account").hidden = account !== null;
}

function renderControls(target) {
    $("switch-user").disabled = target.busy;
    $("create-account").disabled = target.busy;
    $("topup-amount").disabled = target.busy || !target.account;
    $("topup-submit").disabled = target.busy || !target.account;
    $("order-submit").disabled = target.busy;
    $("refresh").disabled = target.busy || Boolean(target.refreshing);
}

function renderOrders(target) {
    const orders = target.orders || [];
    const loading = target.orders === undefined && !target.ordersError;
    const pending = orders.filter(order => order.status === "NEW").length;
    $("orders-summary").textContent = loading
        ? "Загрузка заказов…"
        : target.orders === undefined
            ? "Список временно недоступен"
            : `Всего: ${orders.length} · В обработке: ${pending}`;
    $("orders-error").hidden = !target.ordersError;
    $("orders-error").textContent = target.ordersError || "";
    $("orders-empty").hidden = target.orders === undefined || orders.length !== 0;
    $("orders-table").hidden = orders.length === 0;
    const rows = $("order-rows");
    rows.replaceChildren();

    for (const order of orders) {
        const row = element("tr");
        const title = element("td");
        title.append(
            element("div", order.description, "order-description"),
            element("div", order.id.slice(0, 8), "order-id"),
        );
        const status = element("td");
        status.append(statusBadge(order));
        if (order.reason) status.append(element("div", reasons[order.reason] || order.reason, "reason"));
        const actions = element("td");
        const button = element("button", "Подробнее", "text-button");
        button.type = "button";
        button.addEventListener("click", () => openOrder(order));
        actions.append(button);

        row.append(
            title,
            element("td", dateFormat.format(new Date(order.created_at)), "order-date"),
            element("td", formatMoney(order.amount), "order-price"),
            status,
            actions,
        );
        rows.append(row);
    }
}

function renderConnection(target) {
    const connection = $("connection");
    const hasError = target.balanceError || target.ordersError;
    connection.classList.toggle("ready", !hasError && target.loaded);
    connection.classList.toggle("failed", Boolean(hasError));
    $("connection-text").textContent = hasError
        ? "Ошибка соединения"
        : target.loaded ? "Автообновление каждые 2 сек." : "Загрузка";
}

async function fetchAccount(target) {
    try {
        return await api(target.userId, "GET", "/accounts/balance");
    } catch (error) {
        if (error instanceof APIError && error.status === 404) return null;
        throw error;
    }
}

function refresh(target = session) {
    if (target.refreshing) return target.refreshing;
    target.refreshing = (async () => {
        const [balance, orders] = await Promise.allSettled([
            fetchAccount(target),
            api(target.userId, "GET", "/orders"),
        ]);
        if (target !== session) return;

        if (balance.status === "fulfilled") {
            target.account = balance.value;
            target.balanceError = "";
        } else {
            target.balanceError = errorMessage(balance.reason);
        }

        const prevOrders = JSON.stringify(target.orders);
        const prevError = target.ordersError;
        if (orders.status === "fulfilled") {
            target.orders = orders.value;
            target.ordersError = "";
        } else {
            target.ordersError = errorMessage(orders.reason);
        }
        target.loaded = true;
        renderAccount(target);
        if (prevOrders !== JSON.stringify(target.orders) || prevError !== target.ordersError) {
            renderOrders(target);
            const order = target.orders?.find(item => item.id === selectedOrder);
            if (dialog.open && order) renderDetail(order);
        }
        renderConnection(target);
    })().finally(() => {
        target.refreshing = null;
        if (target === session) renderControls(target);
    });
    renderControls(target);
    return target.refreshing;
}

function switchUser(userId) {
    if (dialog.open) dialog.close();
    selectedOrder = null;
    session = {userId, account: undefined, orders: undefined, busy: false, loaded: false};
    $("user-id").value = userId;
    $("topup-form").reset();
    $("order-form").reset();
    notice("");
    try {
        localStorage.setItem("vyshmarket-user", userId);
    } catch {
        // The dashboard also works when browser storage is disabled.
    }
    renderAccount(session);
    renderOrders(session);
    renderConnection(session);
    refresh(session);
}

async function perform(action, message, done) {
    const target = session;
    if (target.busy) return;
    target.busy = true;
    renderControls(target);
    notice("");
    try {
        await target.refreshing;
        await action(target.userId);
        if (target === session) {
            notice(message);
            if (done) done();
        }
    } catch (error) {
        if (target === session) notice(errorMessage(error), true);
    } finally {
        if (target === session) await refresh(target);
        target.busy = false;
        if (target === session) renderControls(target);
    }
}

function renderDetail(order) {
    const detail = $("order-detail");
    const description = element("h3", order.description);
    const amount = element("p", formatMoney(order.amount), "detail-amount");
    const fields = element("dl", undefined, "detail-list");
    const values = [
        ["ID заказа", order.id],
        ["Создан", dateFormat.format(new Date(order.created_at))],
        ["Статус", order.status],
    ];
    if (order.reason) values.push(["Причина отмены", reasons[order.reason] || order.reason]);
    for (const [label, value] of values) {
        const row = element("div");
        row.append(element("dt", label), element("dd", value));
        fields.append(row);
    }
    detail.replaceChildren(description, amount, statusBadge(order), fields);
}

async function openOrder(order) {
    const target = session;
    selectedOrder = order.id;
    renderDetail(order);
    dialog.showModal();
    try {
        const result = await api(target.userId, "GET", `/orders/${encodeURIComponent(order.id)}`);
        if (target === session && dialog.open && selectedOrder === result.id) renderDetail(result);
    } catch (error) {
        if (target === session && dialog.open && selectedOrder === order.id) {
            $("order-detail").append(element("p", errorMessage(error), "reason"));
        }
    }
}

$("user-form").addEventListener("submit", event => {
    event.preventDefault();
    const userId = $("user-id").value.trim();
    if (!/^[\x20-\x7e]{1,128}$/.test(userId)) {
        notice("Введите ID пользователя латиницей, например student-01.", true);
        return;
    }
    if (!session.busy) switchUser(userId);
});

$("create-account").addEventListener("click", () => {
    perform(userId => api(userId, "POST", "/accounts"), "Счёт создан.");
});

$("topup-form").addEventListener("submit", event => {
    event.preventDefault();
    let amount;
    try {
        amount = parseAmount($("topup-amount").value);
    } catch (error) {
        notice(error.message, true);
        return;
    }
    perform(
        userId => api(userId, "POST", "/accounts/top-up", {amount}),
        "Счёт пополнен.",
        () => $("topup-form").reset(),
    );
});

$("order-form").addEventListener("submit", event => {
    event.preventDefault();
    let amount;
    try {
        amount = parseAmount($("order-amount").value);
    } catch (error) {
        notice(error.message, true);
        return;
    }
    const description = $("description").value.trim();
    if (!description || new TextEncoder().encode(description).length > 1000) {
        notice("Введите описание заказа до 1000 байт.", true);
        return;
    }
    perform(
        userId => api(userId, "POST", "/orders", {amount, description}),
        "Заказ создан. Статус оплаты появится автоматически.",
        () => $("order-form").reset(),
    );
});

$("refresh").addEventListener("click", () => refresh());
dialog.addEventListener("close", () => { selectedOrder = null; });

let initialUser = "demo";
try {
    const stored = localStorage.getItem("vyshmarket-user");
    if (stored && /^[\x20-\x7e]{1,128}$/.test(stored)) initialUser = stored;
} catch {
    // A session can still be selected without browser storage.
}
switchUser(initialUser);
setInterval(() => {
    if (!session.busy && !document.hidden) refresh();
}, 2000);
document.addEventListener("visibilitychange", () => {
    if (!document.hidden && !session.busy) refresh();
});
