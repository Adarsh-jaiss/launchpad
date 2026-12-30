// Navigation adapter for the offline HTML export. Only fixture HTML is rendered.
const preview = document.getElementById("preview");
let sampleCloud = false;
function renderPreview() {
    let path = location.hash.slice(1) || "/dashboard";
    if (!sampleCloud && path.startsWith("/deployments")) path = "/integrations?setup=cloudflare";
    if (path.startsWith("/integrations") && sampleCloud) path = "/integrations?sample=on";
    else if (path === "/integrations?sample=on") path = "/integrations";
    preview.innerHTML = pages[path] || pages[path.split("?")[0]] || pages["/dashboard"];
    if (sampleCloud && !preview.querySelector(".nav-main a[href='/deployments']")) {
        const enabled = new DOMParser().parseFromString(pages["/integrations?sample=on"],"text/html");
        const link = enabled.querySelector(".nav-main a[href='/deployments']");
        preview.querySelector(".nav-main a[href='/rollbacks']")?.after(link);
    }
    const integration = preview.querySelector("[data-integration]");
    if (integration) integration.onsubmit = e => {
        e.preventDefault();
        sampleCloud = e.submitter?.value === "connect";
        location.hash = sampleCloud ? "/deployments" : "/integrations";
        renderPreview();
    };
    for (let depth=0; depth<2; depth++) {
        for (const section of preview.querySelectorAll("div[hx-get]:not([data-loaded])")) {
            section.dataset.loaded = "true";
            const fragment = pages[section.getAttribute("hx-get")];
            if (fragment) section.innerHTML = fragment;
        }
    }
    for (const a of preview.querySelectorAll("a[href^='/']")) {
        const url = a.getAttribute("href");
        if (pages[url]) a.setAttribute("href", "#" + url);
        else if (url.includes("kit.zip")) a.setAttribute("href", "cloudflare-kit.zip");
        else if (url.includes("download=")) a.remove();
    }
    for (const e of preview.querySelectorAll("[onchange]")) {
        e.removeAttribute("onchange");
        e.onchange = () => {
            const query = new URLSearchParams(new FormData(e.form));
            if (query.get("repo") === "") query.delete("repo");
            location.hash = e.form.getAttribute("action") + (query.size ? "?" + query : "");
        };
    }
    for (const form of preview.querySelectorAll("form[method=get],form[action='/repos']")) {
        form.onsubmit = e => {
            e.preventDefault();
            const q = new FormData(form);
            if (["/rollbacks","/deployments"].includes(form.getAttribute("action"))) {
                location.hash = form.getAttribute("action") + (q.get("repo") ? "?repo="+q.get("repo") : "");
                return;
            }
            const service = form.querySelector("[name=service_id] option:checked");
            const selector = form.getAttribute("action")==="/repos" ? ".repo-card" : ".run-row";
            if (form.closest("dialog")) {
                const list = new DOMParser().parseFromString(pages["/repos"],"text/html");
                document.getElementById("command-results").innerHTML=list.querySelector("#repo-list-panel").outerHTML;
                for (const a of document.querySelectorAll("#command-results a")) a.setAttribute("href","#"+a.getAttribute("href"));
            }
            for (const item of preview.querySelectorAll(selector)) {
                const text = item.textContent.toLowerCase();
                const values = ["q","status","branch","actor","workflow"].map(k=>q.get(k)||"");
                for (const key of ["visibility","repository_id"]) {
                    const select = form.querySelector('[name="'+key+'"]');
                    if (select?.value) values.push(select.selectedOptions[0].textContent);
                }
                const mismatch = service?.value && (service.dataset.repository !== item.dataset.repository || service.dataset.workflow !== item.dataset.workflow);
                item.hidden = mismatch || !values.every(value=>text.includes(value.toLowerCase()));
            }
        };
    }
    preview.querySelector("#command-palette input")?.addEventListener("input", e=>e.target.form.requestSubmit());
}
preview.addEventListener("click", e=>{
    const load = e.target.closest("button[hx-get]");
    if (load) {
        const box=load.closest("div").parentElement.querySelector(".job-log-container");
        if (box) box.innerHTML=pages[load.getAttribute("hx-get")]||"Sample log unavailable";
    }
    const toggle = e.target.closest("button[hx-post],button[hx-delete]");
    if (toggle) {
        toggle.textContent = toggle.textContent.trim()==="Connect"?"Disconnect":"Connect";
        showToast("Preview only · no GitHub changes", "info");
    }
});
window.addEventListener("hashchange",renderPreview);
renderPreview();
