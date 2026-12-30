// Exercise the same standalone UI shipped by the Docker preview target.
const assert = require("node:assert/strict");
const {readFileSync} = require("node:fs");
const {JSDOM, VirtualConsole} = require("jsdom");
const errors = [];
const virtualConsole = new VirtualConsole();
virtualConsole.on("jsdomError", e => errors.push(e.message));
const dom = new JSDOM(readFileSync(process.argv[2] || "bin/launchpad.html","utf8"), {
    runScripts:"dangerously", url:"https://preview.example/", virtualConsole,
    beforeParse(window) {
        window.fetch = () => { throw new Error("Unexpected network request in preview"); };
    }
});
const {window} = dom;
const $ = selector => window.document.querySelector(selector);
const all = selector => [...window.document.querySelectorAll(selector)];
function input(selector, value) {
    const field = $(selector);
    field.value = value;
    field.dispatchEvent(new window.Event("input", {bubbles:true}));
}
function navigate(path) {
    window.location.hash = path;
    window.dispatchEvent(new window.Event("hashchange"));
    assert.equal($("main h1")?.textContent === "Overview", path === "/dashboard", path);
}

try {
    assert.equal($("main h1")?.textContent,"Overview");
    assert.equal($("a[href='#/deployments']"),null);
    assert.ok($("a[href='#/rollbacks']"));
    navigate("/rollbacks");
    assert.equal(all("[data-event]").length,3);
    input("[data-filter-activity]","database apply");
    assert.equal(all("[data-event]:not([hidden])").length,1);
    navigate("/rollbacks?repo=101");
    assert.equal(all("[data-event]").length,1);
    assert.ok(!$("[data-event]").textContent.includes("frontend"));
    assert.ok($("a[href='#/repos/acme-corp/api-gateway/actions?workflow=2']"));
    navigate("/dashboard");
    assert.ok($("a[href='#/services/2']"));
    navigate("/repos");
    $("[data-select-all]").click();
    const selected = all("[data-connect-many] input[name=repo]:checked");
    assert.ok(selected.length > 0);
    assert.equal($("[data-selection-count]").textContent,selected.length+" selected");
    $("[data-connect-many] button").click();
    assert.match($("[data-selection-count]").textContent,/Preview only/);
    navigate("/services");
    assert.equal(all("[data-registry-item]").length,4);
    input("[data-registry-search]","portal");
    assert.equal(all("[data-registry-item]:not([hidden])").length,1);
    input("[data-registry-search]","no-match");
    assert.equal($("[data-registry-empty]").hidden,false);
    navigate("/services?repo=102");
    assert.equal(all("[data-registry-item]").length,2);
    navigate("/services/1");
    assert.equal(all(".env-history").length,2);
    assert.ok(!$("#main-content").textContent.includes("api-staging"));
    assert.equal($("a[href='#/pipelines?service_id=1']").textContent.trim(),"View pipeline");
    navigate("/services?archived=1");
    assert.ok($("#main-content").textContent.includes("Legacy gateway"));
    navigate("/services/5");
    assert.equal($("input[name=operation]").value,"reactivate");
    assert.equal($("input[name=slug]"), null);
    navigate("/services/new?repo=102");
    input("input[name=name]", "Product API");
    assert.equal($("input[name=slug]").value, "product-api");
    input("input[name=slug]", "custom-slug");
    input("input[name=name]", "Updated name");
    assert.equal($("input[name=slug]").value, "custom-slug");
    input("input[name=team]", "Ops");
    $("form[data-registry]").requestSubmit();
    assert.match($("[data-registry] [role=alert]").textContent, /no changes were saved/);
    navigate("/pipelines");
    $("select[name=service_id]").value = "2";
    $("form[action='/pipelines']").requestSubmit();
    const visible = all(".run-row:not([hidden])");
    assert.equal(visible.length,1);
    assert.equal(visible[0].dataset.repository,"102");
    assert.equal(visible[0].dataset.workflow,"2");
    navigate("/deployments");
    assert.match($("#main-content").textContent,/Connect your Cloudflare account/);
    assert.equal($("input[name=token]"),null);
    navigate("/integrations");
    assert.ok($("a[href='#/integrations?setup=cloudflare']"));
    navigate("/integrations?setup=cloudflare");
    $("[data-integration] button").click();
    assert.ok($("a[href='#/deployments']"));
    navigate("/deployments?repo=102");
    assert.ok($("#main-content").textContent.includes("Roll back to this release"));
    assert.equal(all(".release-evidence").length,2);
    assert.match($("#variables").textContent,/DATABASE_URL/);
    const change = $("#variables form[data-secret]");
    change.elements.env_value.value="demo";
    change.querySelector("[value=replace]").click();
    assert.equal(change.elements.env_value.value,"");
    assert.match(change.querySelector("[role=alert]").textContent,/no secrets changed/);
    const rotate = $("[value=rotate]").form;
    rotate.elements.token.value="demo-token";
    rotate.querySelector("[value=rotate]").click();
    assert.equal(rotate.elements.token.value,"");
    assert.match(rotate.querySelector("[role=alert]").textContent,/no secrets changed/);

    assert.match($("#main-content").textContent, /Restore target/);
    $("[data-probe] button").click();
    assert.match($("[data-probe] [role=status]").textContent, /Preview only/);
    navigate("/deployments");
    $("[data-add-service]").click();
    assert.equal(all(".service-editor").length,2);
    assert.equal($("[name=cache]").checked,false);
    assert.equal($("[name=storage]").checked,false);
    $("[data-add-variable]").click();
    const picker=$("[name=env_service]");
    assert.equal(picker.options.length,2);
    picker.value="1";
    $("[data-remove-service]").click();
    assert.equal(picker.value,"");
    picker.value="0";
    input("[name=env_name]","CACHE_HOST");
    input("[name=env_value]","demo-value");
    $("[data-cloud] .btn-primary").click();
    assert.match($("[data-cloud] [role=alert]").textContent,/No commit/);
    assert.equal($("[name=env_value]").value,"");
    assert.ok(!$("#main-content").textContent.includes("demo-value"));
    $("[data-remove-variable]").click();
    assert.equal($("[name=env_name]"),null);
    assert.equal(all(".service-editor").length,1);
    navigate("/integrations");
    $("[data-integration] button").click();
    assert.equal($("a[href='#/deployments']"),null);
    navigate("/deployments");
    assert.equal($("[data-add-service]"),null);
    assert.deepEqual(errors,[]);
    console.log("Portable preview navigation, service forms, scope, filters and deployment controls passed");
} finally {
    window.close();
}
