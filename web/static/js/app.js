// Launchpad - JS for htmx enhancements

// Mobile sidebar toggle
function toggleSidebar() {
    var sidebar = document.getElementById("sidebar");
    var backdrop = document.getElementById("sidebar-backdrop");
    if (!sidebar) return;
    sidebar.classList.toggle("open");
    if (backdrop) backdrop.classList.toggle("hidden");
}

// Close sidebar on navigation (mobile)
document.body.addEventListener("htmx:beforeRequest", function () {
    var sidebar = document.getElementById("sidebar");
    var backdrop = document.getElementById("sidebar-backdrop");
    if (sidebar && window.innerWidth < 768) {
        sidebar.classList.remove("open");
        if (backdrop) backdrop.classList.add("hidden");
    }
});

// Toast notifications triggered by HX-Trigger response header
document.body.addEventListener("showToast", function (e) {
    const { message, type } = e.detail;
    showToast(message, type || "info");
});

function showToast(message, type) {
    const container = document.getElementById("toast-container");
    if (!container) return;

    const toast = document.createElement("div");
    toast.className = `toast toast-${type}`;
    toast.textContent = message;
    container.appendChild(toast);

    setTimeout(function () {
        toast.style.opacity = "0";
        toast.style.transform = "translateX(100%)";
        toast.addEventListener("transitionend", function () {
            toast.remove();
        });
    }, 3000);
}

// Handle 401 responses from htmx requests (session expired)
document.body.addEventListener("htmx:responseError", function (e) {
    if (e.detail.xhr.status === 401) {
        window.location.href = "/login";
    }
});

// Command palette (Cmd+K / Ctrl+K)
document.addEventListener("keydown", function (e) {
    if ((e.metaKey || e.ctrlKey) && e.key === "k") {
        e.preventDefault();
        const dialog = document.getElementById("command-palette");
        if (!dialog) return;
        if (dialog.open) {
            dialog.close();
        } else {
            dialog.showModal();
            const input = dialog.querySelector("input");
            if (input) {
                input.value = "";
                input.focus();
            }
        }
    }
});

// Close command palette on Escape or backdrop click
document.addEventListener("click", function (e) {
    const dialog = document.getElementById("command-palette");
    if (dialog && dialog.open && e.target === dialog) {
        dialog.close();
    }
});

// Dynamic row management for advanced step forms
function addRow(container) {
    var tmpl = container.querySelector("[data-row-template]");
    if (!tmpl) return;
    var countInput = container.querySelector("[data-count]");
    var count = parseInt(countInput.value, 10);
    var html = tmpl.innerHTML.replace(/__IDX__/g, count);
    var wrapper = document.createElement("div");
    wrapper.innerHTML = html.trim();
    var row = wrapper.firstElementChild;
    container.querySelector("[data-rows]").appendChild(row);
    countInput.value = count + 1;
}

function removeRow(btn) {
    var row = btn.closest("[data-row]");
    var container = row.closest("[data-dynamic]");
    row.remove();
    reindexRows(container);
}

function reindexRows(container) {
    var rows = container.querySelectorAll("[data-row]");
    rows.forEach(function (row, i) {
        row.querySelectorAll("input,select,textarea").forEach(function (input) {
            input.name = input.name.replace(/__\d+__/, "__" + i + "__");
        });
    });
    var countInput = container.querySelector("[data-count]");
    if (countInput) countInput.value = rows.length;
}

// Keep an expanded job or log intact until the reader closes it.
let feed, pendingRefresh = false;
function updateFeed() {
    const list = document.querySelector("#pipeline-results[hx-get]");
    if (!list) return;
    pendingRefresh = !!list.querySelector("details[open]");
    if (pendingRefresh) {
        document.getElementById("feed-state").textContent = "Updates pending · close open runs to refresh";
        return;
    }
    htmx.trigger(list, "refreshRuns");
}

function setupFeed() {
    feed?.close();
    pendingRefresh = false;
    const state = document.getElementById("feed-state");
    if (!state || !window.htmx || !window.EventSource) return;
    feed = new EventSource("/api/v1/events");
    feed.onopen = () => { state.textContent = "Connected"; };
    feed.onerror = () => { state.textContent = "Updates paused · refresh to reconnect"; };
    feed.addEventListener("refresh", updateFeed);
}

function localTimes() {
    document.querySelectorAll("time[data-local]").forEach(t => {
        t.textContent = new Date(t.dateTime).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });
    });
}

document.addEventListener("toggle", e => {
    if (pendingRefresh && e.target.matches(".run-row")) updateFeed();
}, true);
document.body.addEventListener("htmx:afterSwap", e => {
    localTimes();
    if (e.detail.target === document.body) setupFeed();
    if (e.detail.target.id === "pipeline-results") {
        document.getElementById("feed-state").textContent = "Updated " + new Date().toLocaleTimeString();
    }
});
document.body.addEventListener("htmx:responseError", e => {
    const target = e.detail.target;
    if (target?.id === "pipeline-results") {
        document.getElementById("feed-state").textContent = "Refresh failed · data may be stale";
    } else if (target?.closest(".run-row")) {
        target.textContent = "Could not load this run. Check your access or open it on GitHub.";
    }
});
window.addEventListener("pagehide", () => feed?.close());
window.addEventListener("pageshow", () => { localTimes(); setupFeed(); });

document.body.addEventListener("click", async e => {
    const tools = e.target.closest("[data-log-tools]");
    if (!tools) return;
    const log = tools.nextElementSibling;
    const status = tools.querySelector("[role=status]");
    if (e.target.matches("[data-copy-log]")) {
        try {
            await navigator.clipboard.writeText(log.textContent);
            status.textContent = "Copied";
        } catch { status.textContent = "Clipboard unavailable"; }
    }
    if (!e.target.matches("[data-find-log]")) return;
    const query = tools.querySelector("input").value;
    if (!query) return;
    const text = log.textContent;
    const start = tools.dataset.query === query ? Number(tools.dataset.next) : 0;
    let at = text.indexOf(query, start);
    if (at < 0) at = text.indexOf(query);
    if (at < 0) { status.textContent = "No match"; return; }
    tools.dataset.query = query;
    tools.dataset.next = String(at + query.length);
    const hit = document.createElement("mark");
    hit.textContent = query;
    log.replaceChildren(text.slice(0, at), hit, text.slice(at + query.length));
    hit.scrollIntoView({ block: "nearest" });
    status.textContent = "Match found";
});

// Keep the same key when a response is lost. Changing the submitted action
// or fields starts a separate request, still subject to the database lock.
document.addEventListener("submit", async function (event) {
    const form = event.target;
    if (!form.matches("form[data-action]")) return;
    event.preventDefault();
    if (form.getAttribute("action") === "/preview" || form.getAttribute("action") === "/preview/policy") {
        showToast("Preview only · no workflow was changed or run", "info");
        return;
    }
    if (form.dataset.busy) return;
    const body = new URLSearchParams(new FormData(form, event.submitter));
    if (form.dataset.payload !== body.toString()) {
        form.dataset.payload = body.toString();
        form.dataset.request = crypto.randomUUID();
    }
    form.dataset.busy = "1";
    const buttons = form.querySelectorAll("button");
    buttons.forEach(b => b.disabled = true);
    let message = form.querySelector("[role=alert]");
    if (!message) {
        message = document.createElement("p");
        message.setAttribute("role", "alert");
        message.className = "w-full text-status-pending";
        form.append(message);
    }
    message.textContent = "Checking permissions and workflow revision…";
    try {
        const res = await fetch(form.action, {
            method: "POST", body, redirect: "error",
            headers: {"Idempotency-Key": form.dataset.request}
        });
        if (res.status === 204 || res.status === 202) {
            window.location.reload();
            return;
        }
        message.textContent = res.headers.get("Content-Type")?.includes("application/json")
            ? (await res.json()).message : "Access unavailable. Check your session and repository connection.";
    } catch {
        message.textContent = "No response. Check request history before retrying.";
    }
    delete form.dataset.busy;
    buttons.forEach(b => b.disabled = false);
});

// Poll only small status responses. Preserve typed reasons and open job logs.
async function refreshActionRequests() {
    const pending = document.querySelectorAll("[data-request-status]");
    if (!pending.length || document.hidden) return;
    for (const row of pending) {
        if (!row.isConnected) return;
        try {
            const response = await fetch(row.dataset.requestStatus, {redirect: "error"});
            if (!response.ok) return;
            const result = await response.json();
            if (!row.isConnected || result.state === row.dataset.state) continue;
            const editing = document.querySelector("form[data-action] :focus, form[data-busy], #main-content details[open], form[data-action] input[name=reason]:not(:placeholder-shown)");
            if (editing) {
                const notice = document.querySelector("#requests h2 span");
                if (notice) notice.textContent = "Status changed · refresh for updates";
                return;
            }
            window.location.reload();
            return;
        } catch {
            return;
        }
    }
}
let checkingActions = false;
window.setInterval(async () => {
    if (checkingActions) return;
    checkingActions = true;
    try { await refreshActionRequests(); }
    finally { checkingActions = false; }
}, 15000);

document.addEventListener("input", event => {
    if (!event.target.matches("[data-filter-activity]")) return;
    const query = event.target.value.trim().toLowerCase();
    const rows = [...document.querySelectorAll("[data-event]")];
    rows.forEach(row => row.hidden = !row.textContent.toLowerCase().includes(query));
    document.querySelector("[data-empty-events]").hidden = rows.some(row => !row.hidden);
});

function refreshServiceChoices(form, removed = -1) {
    const services = [...form.querySelectorAll(".service-editor")];
    for (const select of form.querySelectorAll("select[name=env_service]")) {
        const previous = select.value;
        const position = Number(previous);
        select.replaceChildren(...services.map((service,i) => {
            const directory = service.querySelector("[name=directory]").value;
            const route = service.querySelector("[name=prefix]").value;
            return new Option(directory + " · " + route, String(i));
        }));
        if (removed >= 0 && position === removed || previous === "" && select.dataset.initialized) {
            select.prepend(new Option("Choose a service", ""));
            select.value = "";
        } else {
            select.value = String(removed >= 0 && position > removed ? position-1 : position);
        }
        select.dataset.initialized = "1";
    }
}
document.addEventListener("click", event => {
    const button = event.target.closest("[data-add-variable], [data-remove-variable]");
    if (!button) return;
    const form = button.form;
    const rows = form.querySelector("[data-variables]");
    if (button.hasAttribute("data-remove-variable")) {
        button.closest(".variable-editor").remove();
    } else if (rows.children.length < 32) {
        rows.append(form.querySelector("[data-variable-template]").content.cloneNode(true));
        refreshServiceChoices(form);
        rows.lastElementChild.querySelector("[name=env_name]").focus();
    }
    form.querySelector("[data-add-variable]").disabled = rows.children.length >= 32;
});
document.addEventListener("submit", async event => {
    const form = event.target;
    if (!form.matches("[data-secret]")) return;
    event.preventDefault();
    if (form.dataset.busy) return;
    const label = form.querySelector("[role=alert]");
    const secretField = form.querySelector("input[type=password]");
    const remove = event.submitter?.value === "remove";
    if (form.hasAttribute("data-sample")) {
        secretField.value = "";
        label.textContent = "Preview only · no secrets changed.";
        return;
    }
    if (remove && !window.confirm("Remove " + form.elements.env_name.value + " from GitHub? Its value cannot be recovered.")) return;
    const body = new URLSearchParams(new FormData(form,event.submitter));
    if (remove) body.delete("env_value");
    secretField.value = "";
    form.dataset.busy = "1";
    label.textContent = "Updating GitHub secrets…";
    try {
        const res = await fetch(form.action,{method:"POST",body,redirect:"error"});
        if (res.status === 204) { location.reload(); return; }
        label.textContent = res.headers.get("Content-Type")?.includes("application/json")
            ? (await res.json()).message : "Check repository access before retrying.";
    } catch { label.textContent = "Update unconfirmed. Check GitHub before retrying."; }
    finally { delete form.dataset.busy; }
});

function drawRoutes(form) {
    const count = form.querySelectorAll(".service-editor").length;
    document.querySelector("[data-service-count]").textContent = count + (count === 1 ? " service" : " services");
    form.querySelector("[data-add-service]").disabled = count >= 6;
    document.querySelector("[data-kv]").hidden = !form.elements.cache.checked;
    document.querySelector("[data-r2]").hidden = !form.elements.storage.checked;
}
document.addEventListener("click", event => {
    const button = event.target.closest("[data-add-service], [data-remove-service]");
    if (!button) return;
    const form = button.form;
    const services = form.querySelector("[data-services]");
    const removed = [...services.children].indexOf(button.closest(".service-editor"));
    if (button.hasAttribute("data-remove-service")) {
        button.closest(".service-editor").remove();
    } else if (services.children.length < 6) {
        const row = services.firstElementChild.cloneNode(true);
        const name = services.children.length === 1 ? "api" : "service-" + (services.children.length+1);
        const prefix = row.querySelector("[name=prefix]");
        prefix.readOnly = false;
        prefix.value = "/" + name;
        row.querySelector("[name=directory]").value = name;
        const remove = document.createElement("button");
        remove.className = "btn btn-danger";
        remove.type = "button";
        remove.dataset.removeService = "";
        remove.textContent = "Remove";
        row.append(remove);
        services.append(row);
    }
    refreshServiceChoices(form,removed);
    drawRoutes(form);
});
document.addEventListener("change", event => {
    if (event.target.closest("[data-cloud]")) {
        if (event.target.matches("[name=directory],[name=prefix]")) refreshServiceChoices(event.target.form);
        drawRoutes(event.target.form);
    }
});
document.addEventListener("submit", async event => {
    const form = event.target;
    if (!form.matches("[data-cloud]")) return;
    event.preventDefault();
    const label = form.querySelector("[role=alert]");
    if (form.dataset.busy) return;
    if (form.hasAttribute("data-sample")) {
        const routes = [...form.querySelectorAll(".service-editor")].map(row =>
            row.querySelector("[name=prefix]").value + " → " + row.querySelector("[name=directory]").value + ":" + row.querySelector("[name=port]").value);
        label.style.color = "var(--color-accent)";
        const variables = form.querySelectorAll("[name=env_value]");
        variables.forEach(field => field.value = "");
        label.textContent = "Preview only · " + routes.join(" · ") + " · " + variables.length + " variables. No commit or deployment was made.";
        return;
    }
    const submit = event.submitter || form.querySelector("button.btn-primary");
    submit.disabled = true;
    form.dataset.busy = "1";
    label.textContent = "Checking the branch, installing the workflow and queuing deployment…";
    try {
        const body = new URLSearchParams(new FormData(form));
        form.querySelectorAll("input[type=password]").forEach(field => field.value = "");
        const response = await fetch(form.action, {method: "POST", body, redirect: "error"});
        if (response.status === 202) { location.reload(); return; }
        label.textContent = response.headers.get("Content-Type")?.includes("application/json")
            ? (await response.json()).message : "Unable to connect. Check your session.";
    } catch { label.textContent = "Connection interrupted. Check GitHub settings before retrying."; }
    finally { delete form.dataset.busy; submit.disabled = false; }
});

// Service registration and filtering work in both the live and portable UI.
document.addEventListener("input", event => {
    const input = event.target;
    if (input.matches("[data-registry-search]")) {
        const query = input.value.toLowerCase().trim();
        const rows = [...document.querySelectorAll("[data-registry-item]")];
        for (const row of rows) row.hidden = !(row.textContent+" "+row.dataset.registryItem).toLowerCase().includes(query);
        const empty = document.querySelector("[data-registry-empty]");
        if (empty) empty.hidden = rows.some(row => !row.hidden);
    }
    if (!input.closest("form[data-registry]")) return;
    const slug = input.form.elements.slug;
    if (!slug || slug.readOnly) return;
    if (input === slug) slug.dataset.edited = slug.value ? "true" : "";
    if (input.name === "name" && !slug.dataset.edited) {
        slug.value = input.value.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^[^a-z]+/, "").slice(0,63).replace(/-$/, "");
    }
});
document.addEventListener("submit", async event => {
    const form = event.target;
    if (!form.matches("form[data-registry]")) return;
    event.preventDefault();
    if (form.dataset.busy) return;
    const label = form.querySelector("[role=alert]");
    if (form.hasAttribute("data-sample")) {
        label.style.color = "var(--color-accent)";
        const name = form.elements.namedItem("name")?.value || "Service";
        label.textContent = "Preview only · " + name + " · no changes were saved.";
        return;
    }
    const submit = form.querySelector("button");
    submit.disabled = true;
    form.dataset.busy = "1";
    label.textContent = "";
    try {
        const response = await fetch(form.action, {method:"POST", body:new URLSearchParams(new FormData(form)),
            headers:{"X-Launchpad-Form":"1"}, redirect:"error"});
        const path = response.headers.get("Location");
        if (response.status === 204 && /^\/services\/[1-9]\d*$/.test(path)) {
            location.assign(path);
            return;
        }
        label.textContent = response.headers.get("Content-Type")?.includes("text/plain")
            ? await response.text() : "Check your connection and sign in again.";
    } catch {
        label.textContent = "Unable to confirm the change. Check Services before retrying.";
    } finally {
        delete form.dataset.busy;
        submit.disabled = false;
    }
});

document.addEventListener("submit", async event => {
    const form = event.target;
    if (!form.matches("[data-probe]")) return;
    event.preventDefault();
    const label = form.querySelector("[role=status]");
    const button = form.querySelector("button");
    if (button.disabled) return;
    if (form.hasAttribute("data-sample")) {
        label.textContent = "Preview only · sample release and both services match";
        return;
    }
    button.disabled = true;
    label.textContent = "Checking release, Worker version and service health…";
    label.className = "subtle";
    try {
        const response = await fetch(form.action, {method:"POST", body:new URLSearchParams(new FormData(form)), redirect:"error"});
        if (response.status === 204) {
            label.textContent = "Release, Worker version and all checks matched at " + new Date().toLocaleTimeString();
            label.className = "text-status-success text-xs";
        } else {
            label.textContent = response.status === 409 ? await response.text() : "Verification unavailable. Refresh and check your access.";
            label.className = "text-status-failure text-xs";
        }
    } catch {
        label.textContent = "No response. Current health is unknown.";
    } finally {
        button.disabled = false;
    }
});

// The selection is explicit, including when GitHub returns multiple pages.
document.addEventListener("change", event => {
    const form = event.target.closest("[data-connect-many]");
    if (!form) return;
    const all = form.querySelector("[data-select-all]");
    const choices = [...form.querySelectorAll("input[name=repo]")];
    if (event.target === all) choices.forEach(choice => choice.checked = all.checked);
    const selected = choices.filter(choice => choice.checked).length;
    all.checked = selected === choices.length;
    all.indeterminate = selected > 0 && selected < choices.length;
    form.querySelector("[data-selection-count]").textContent = selected + " selected";
});
document.addEventListener("submit", event => {
    const form = event.target;
    if (!form.matches("[data-connect-many]")) return;
    if (!form.querySelector("input[name=repo]:checked")) {
        event.preventDefault();
        form.querySelector("[data-selection-count]").textContent = "Select at least one repository.";
    } else if (form.hasAttribute("data-sample")) {
        event.preventDefault();
        form.querySelector("[data-selection-count]").textContent = "Preview only · no connections changed.";
    }
});
