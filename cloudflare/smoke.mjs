import assert from "node:assert/strict";
import {pathToFileURL} from "node:url";

// A remote smoke probe never submits credentials or follows the GitHub redirect.
export async function smoke(base,send=fetch,{local=false}={}){
    const url=new URL(base);
    assert.ok(url.protocol==="https:" || ["localhost","127.0.0.1"].includes(url.hostname));
    const get=path=>send(new URL(path,url),{redirect:"manual",signal:AbortSignal.timeout(30000)});
    for(const path of ["/healthz","/readyz","/login","/static/css/app.css","/static/js/app.js"]){
        const res=await get(path);
        assert.equal(res.status,200,path);
        const body=await res.text();
        assert.ok(body.length>0,path);
        if(path==="/readyz" && !local && url.origin==="https://launchpad.sixteenlabs.space"){
            const country=res.headers.get("x-launchpad-country");
            const code=/^[A-Z]{2}$/.test(country)?country:"unknown";
            const db=res.headers.get("server-timing")?.match(/(?:^|,\s*)db;dur=(\d+(?:\.\d+)?)(?:,|$)/)?.[1];
            console.log("Container country",code,"| Database readiness",db?db+" ms":"unmeasured");
            if(!["SG","IN"].includes(code))
                throw new Error("Live container placement is "+code+". Expected SG or IN. The release remains deployed.");
        }
        if(path==="/login")assert.match(body,/Continue with GitHub/);
    }
    for(const path of ["/dashboard","/deployments","/integrations","/rollbacks","/services","/services/new","/services/1","/activity","/pipelines"]){
        const res=await get(path);
        assert.equal(res.status,303,path);
        assert.equal(new URL(res.headers.get("location"),url).href,url.origin+"/login");
    }
    assert.equal((await get("/api/v1/me")).status,401);
    const oauth=await get("/auth/github");
    assert.equal(oauth.status,307);
    const location=new URL(oauth.headers.get("location"));
    assert.equal(location.origin,"https://github.com");
    assert.equal(location.pathname,"/login/oauth/authorize");
    assert.ok(location.searchParams.get("state"));
    assert.ok(location.searchParams.get("code_challenge"));
    const state=oauth.headers.getSetCookie().find(h=>h.startsWith("oauth_state="));
    assert.ok(state && /; HttpOnly/i.test(state) && /; SameSite=Lax/i.test(state),"Missing OAuth state protections");
    if(url.protocol==="https:")assert.ok(/; Secure/i.test(state),"Insecure OAuth cookie");
    assert.equal(location.searchParams.get("redirect_uri"),url.origin+"/auth/github/callback");
    assert.equal(location.searchParams.get("code_challenge_method"),"S256");
    assert.equal(location.searchParams.get("scope"),"repo");
    if(send===fetch)console.log("Launchpad readiness, assets, authentication boundaries and OAuth redirect passed at",url.origin);
}
if(process.argv[1]&&import.meta.url===pathToFileURL(process.argv[1]).href)await smoke(process.argv[2]);
