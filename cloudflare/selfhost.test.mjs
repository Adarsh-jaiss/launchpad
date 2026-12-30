import assert from "node:assert/strict";
import {test} from "node:test";
import {settings,checkDomain} from "./selfhost.mjs";
import {config} from "./deploy.mjs";
import {smoke} from "./smoke.mjs";

const domain="launchpad.sixteenlabs.space";
const zone="sixteenlabs.space";
const env={
    CLOUDFLARE_ACCOUNT_ID:"a".repeat(32),CLOUDFLARE_API_TOKEN:"mock-token",LAUNCHPAD_NAME:"launchpad-sixteenlabs",
    LAUNCHPAD_DOMAIN:domain,GITHUB_OWNER_ID:"123",GITHUB_CLIENT_ID:"fixture",GITHUB_CLIENT_SECRET:"fixture-secret",
    SESSION_SECRET:Buffer.alloc(32,1).toString("base64"),ENCRYPTION_KEY:Buffer.alloc(32,2).toString("base64"),
    DATABASE_URL:"postgresql://fixture@db.example.org/launchpad?sslmode=verify-full"
};
const host=settings(env);

test("custom hostname is the only public route and OAuth origin",()=>{
    const cfg=config(host.project,"release",process.cwd(),"ns","assets",domain);
    assert.equal(cfg.workers_dev,false);
    assert.equal(cfg.preview_urls,false);
    assert.deepEqual(cfg.routes,[{pattern:domain,custom_domain:true}]);
    assert.deepEqual(cfg.placement,{region:"aws:ap-southeast-1"});
    assert.equal(cfg.vars.ROUTING.locationHint,"apac-se");
    const other=config(host.project,"release",process.cwd(),"ns","assets","app.example.com");
    assert.equal(other.placement,undefined);
    assert.equal(other.vars.ROUTING.locationHint,undefined);
    assert.equal(host.runtime[0].BASE_URL,"https://"+domain);
    assert.equal(host.runtime[0].PRODUCTION,"true");
    assert.equal(host.runtime[0].CLOUDFLARE_API_TOKEN,undefined);
    assert.ok(!JSON.stringify(cfg).includes("fixture-secret"));
    assert.equal(settings(env,true).runtime[0].DATABASE_URL,undefined);
});

test("connected repo deployment still uses workers.dev, ignoring project-supplied domain",()=>{
    const p={...host.project,domain,name:"lp-"+(process.env.GITHUB_REPOSITORY_ID||"123")+"-test",subdomain:"sample"};
    const cfg=config(p,"release",process.cwd(),"ns","assets");
    assert.ok(cfg.workers_dev);
    assert.equal(cfg.routes,undefined);
    assert.equal(cfg.placement,undefined);
    assert.equal(cfg.vars.ROUTING.locationHint,undefined);
    const standard=settings({...env,LAUNCHPAD_NAME:p.name,LAUNCHPAD_DOMAIN:"",WORKERS_SUBDOMAIN:"sample"});
    assert.equal(standard.base,"https://"+p.name+".sample.workers.dev");
});

test("reject URL, wildcard, credentials, local databases and dangerous TLS overrides",()=>{
    for(const value of ["*.example.com","http://launchpad.example.net","host.example.org/path","x.y.workers.dev","host.example.org:123","example.net","a..net","x@y.test.net"])
        assert.throws(()=>settings({...env,LAUNCHPAD_DOMAIN:value}),/hostname/);
    for(const value of ["postgres://localhost/x?sslmode=verify-full",env.DATABASE_URL+"&sslmode=disable",env.DATABASE_URL+"&host=localhost","postgres://db.example.org/app","bad secret input"])
        assert.throws(()=>settings({...env,DATABASE_URL:value}),e=>!e.message.includes(value));
    assert.throws(()=>settings({...env,ENCRYPTION_KEY:env.SESSION_SECRET}),/independent keys/);
    assert.throws(()=>settings({...env,GITHUB_OWNER_ID:"9223372036854775808"}),/owner/);
    assert.throws(()=>settings({...env,GITHUB_CLIENT_SECRET:""}),/GITHUB_CLIENT_SECRET/);
});

const zoneID="b".repeat(32);
const binding={hostname:domain,zone_id:zoneID,service:env.LAUNCHPAD_NAME};
function cloud({bound=[],dns=[],status="active",scriptStatus=404,denied=false}={}) {
    return async (url,options)=>{
        const u=new URL(url);
        assert.equal(u.origin,"https://api.cloudflare.com");
        assert.equal(options.headers.Authorization,"Bearer "+env.CLOUDFLARE_API_TOKEN);
        assert.equal(options.redirect,"error");
        assert.equal(options.method,undefined);
        const result=items=>Response.json({success:true,result:items});
        if(denied)return new Response(null,{status:403});
        if(u.pathname==="/client/v4/zones"){
            assert.equal(u.searchParams.get("name"),zone);
            assert.equal(u.searchParams.get("account.id"),env.CLOUDFLARE_ACCOUNT_ID);
            return result([{id:zoneID,name:zone,account:{id:env.CLOUDFLARE_ACCOUNT_ID},status}]);
        }
        if(u.pathname.endsWith("/workers/domains")){
            assert.equal(u.searchParams.get("hostname"),domain);
            return result(bound);
        }
        if(u.pathname.endsWith("/"+zoneID+"/dns_records")){
            assert.equal(u.searchParams.get("name"),domain);
            return result(dns);
        }
        assert.ok(u.pathname.endsWith("/workers/scripts/"+env.LAUNCHPAD_NAME+"/settings"));
        return new Response(null,{status:scriptStatus});
    };
}
test("domain preflight accepts an unused hostname and a matching redeploy",async()=>{
    await checkDomain(host,env.CLOUDFLARE_API_TOKEN,cloud());
    await checkDomain(host,env.CLOUDFLARE_API_TOKEN,cloud({bound:[binding],scriptStatus:200}));
});
test("domain preflight refuses a conflicting service, DNS record, inaccessible or inactive zone",async()=>{
    for(const options of [{bound:[{...binding,service:"other"}]},{bound:[{...binding,zone_id:"other"}]},{dns:[{type:"CNAME"}]},{status:"pending"},{scriptStatus:200},{denied:true}]){
        await assert.rejects(checkDomain(host,env.CLOUDFLARE_API_TOKEN,cloud(options)),/Worker|domain|DNS|zone/);
    }
});

test("smoke probes stop at GitHub and check secure cookies and the custom callback",async()=>{
    const respond=(cookie,origin,country="SG")=>async (url,options)=>{
        assert.equal(url.origin,host.base);
        assert.equal(options.redirect,"manual");
        if(url.pathname==="/api/v1/me")return new Response(null,{status:401});
        if(url.pathname==="/readyz")return new Response("ok",{headers:country?{"x-launchpad-country":country,"server-timing":"db;dur=2.10"}:{}});
        if(url.pathname==="/auth/github"){
            const location=new URL("https://github.com/login/oauth/authorize");
            location.search=new URLSearchParams({redirect_uri:origin+"/auth/github/callback",scope:"repo",state:"fixture",code_challenge:"challenge",code_challenge_method:"S256"});
            return new Response(null,{status:307,headers:{location:location.href,"set-cookie":cookie}});
        }
        if(["/readyz","/healthz","/login","/static/css/app.css","/static/js/app.js"].includes(url.pathname))return new Response("Continue with GitHub");
        return new Response(null,{status:303,headers:{location:"/login"}});
    };
    const cookie="oauth_state=fixture; Path=/; HttpOnly; Secure; SameSite=Lax";
    await smoke(host.base,respond(cookie,host.base));
    await smoke(host.base,respond(cookie,host.base,"IN"));
    await smoke(host.base,respond(cookie,host.base,""),{local:true});
    await assert.rejects(smoke(host.base,respond(cookie,host.base,"NL")),/placement is NL/);
    await assert.rejects(smoke(host.base,respond(cookie,host.base,"")),/placement is unknown/);
    await assert.rejects(smoke(host.base,respond(cookie,"https://old.example.org")));
    await assert.rejects(smoke(host.base,respond(cookie.replace("; Secure",""),host.base)));
});
