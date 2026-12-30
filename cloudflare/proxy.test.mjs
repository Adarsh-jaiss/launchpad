import assert from "node:assert/strict";
import {test} from "node:test";
import {proxy,selectService} from "./proxy.mjs";
import {config,entry,validate,validateRestore} from "./deploy.mjs";

const services=[{directory:".",prefix:"/",health:"/readyz",port:8080},{directory:".",prefix:"/api",health:"/health",port:3000}];
const project={name:"lp-"+(process.env.GITHUB_REPOSITORY_ID||"42")+"-demo",account:"a".repeat(32),subdomain:"staging",cache:true,storage:true,services};
const ctx={waitUntil(p){this.pending=p;}};
const request=(path,opts)=>new Request("https://test.workers.dev"+path,opts);
function fixture(fetch){
    const env={ROUTING:{services,release:"build1"},VERSION:{id:"verified"}};
    services.forEach((_,index)=>env["SERVICE_"+index]={getByName(id){
        assert.equal(id,"build1");return {fetch:req=>fetch(req,index)};
    }});
    return env;
}

test("the first probe and regular traffic use the same hinted release object",async()=>{
    const env=fixture(()=>{throw new Error("missing placement hint")});
    env.ROUTING={services:services.slice(0,1),release:"build1",locationHint:"apac-se"};
    const calls=[];
    env.SERVICE_0={
        idFromName:name=>"id-"+name,
        get(id,options){
            calls.push([id,options.locationHint]);
            return {fetch:async()=>new Response("ok")};
        }
    };
    for(const path of ["/.well-known/launchpad","/dashboard"]){
        assert.equal((await proxy(request(path),env,ctx)).status,200);
    }
    assert.deepEqual(calls,[["id-build1","apac-se"],["id-build1","apac-se"]]);
});

test("generate separate Durable Object bindings, KV and R2",()=>{
    const result=config(project,"release",process.cwd(),"cache-id","assets");
    assert.equal(result.containers.length,2);
    assert.equal(result.durable_objects.bindings[1].class_name,"Service1");
    assert.equal(result.kv_namespaces[0].id,"cache-id");
    assert.equal(result.r2_buckets[0].bucket_name,"assets");
    assert.match(entry(2),/class Service1 extends Application/);
    assert.equal(result.containers[0].scheduling_policy,"durable_object");
    for(const change of [{directory:"../bad"},{port:-1},{health:"https://example.com"},{prefix:"/assets"}]){
        assert.throws(()=>validate({...project,services:[services[0],{...services[1],...change}]}));
    }
});

test("proxy preserves body, query and cookies, strips only a matched route segment",async()=>{
    assert.equal(selectService(services,"/apiary"),0);
    assert.equal(selectService([...services,{prefix:"/api/v2"}],"/api/v2/me"),2);
    const env=fixture(async(req,i)=>{
        assert.equal(i,1);
        assert.equal(req.url,"https://test.workers.dev/session?next=%2F");
        assert.equal(req.headers.get("x-forwarded-host"),"test.workers.dev");
        assert.equal(req.headers.get("x-forwarded-prefix"),"/api");
        assert.equal(req.headers.get("cookie"),"session=abc");
        assert.equal(await req.text(),"payload");
        return new Response("ok",{status:201,headers:{"set-cookie":"cart=1"}});
    });
    const res=await proxy(request("/api/session?next=%2F",{method:"POST",headers:{cookie:"session=abc","x-forwarded-host":"attacker"},body:"payload"}),env,ctx);
    assert.equal(res.status,201);
    assert.equal(res.headers.get("set-cookie"),"cart=1");
});

test("KV is release-scoped, public only, bounded and optional",async()=>{
    const values=new Map();
    let origin=0;
    const env=fixture(req=>{
        origin++;
        const headers={"content-length":"3","cache-control":"public, max-age=120","content-type":"text/css"};
        if(req.url.includes("private"))headers["cache-control"]="private";
        if(req.url.includes("personal"))headers["set-cookie"]="sid=1";
        return new Response("css",{headers});
    });
    env.CACHE={async getWithMetadata(key){return values.get(key);},async put(key,value,{metadata}){values.set(key,{value,metadata});}};
    await proxy(request("/static/app.css"),env,ctx);await ctx.pending;
    assert.ok(values.has("build1:/static/app.css"));
    const hit=await proxy(request("/static/app.css"),env,ctx);
    assert.equal(hit.headers.get("x-launchpad-cache"),"hit");
    for (const headers of [{cookie:"a=b"},{authorization:"Bearer x"},{range:"bytes=0-1"}])await proxy(request("/static/app.css",{headers}),env,ctx);
    for(const path of ["/api/log","/static/private.css","/static/personal.css","/static/app.css?v=1"]){
        await proxy(request(path),env,ctx);await ctx.pending;
    }
    assert.equal(values.size,1);assert.equal(origin,8);
});

test("R2 assets are read only within the selected release",async()=>{
    const env=fixture(()=>{throw Error("unexpected backend call")});
    env.ASSETS={get:async key=>{assert.equal(key,"build1/styles/app.css");return{body:"abc",size:3,httpEtag:'"rev"'}}};
    const res=await proxy(request("/assets/styles/app.css"),env,ctx);
    assert.equal(await res.text(),"abc");
    assert.equal((await proxy(request("/assets/private.env"),env,ctx)).status,404);
    assert.equal((await proxy(request("/assets/a.js",{method:"DELETE"}),env,ctx)).status,405);
});

test("health attests all configured services and fails closed on partial failures",async()=>{
    const env=fixture(async (req,i)=>{
        assert.equal(new URL(req.url).pathname,services[i].health);
        return new Response("",{status:i?502:200});
    });
    const res=await proxy(request("/.well-known/launchpad"),env,ctx);
    assert.equal(res.status,503);
    assert.deepEqual(await res.json(),{release:"build1",version:"verified",checks:[true,false]});
});


test("restore requires both expected release and exact current Worker version",()=>{
    const id=n=>"00000000-0000-0000-0000-00000000000"+n;
    const restore={expected:id(1),expected_version:id(2),target:id(3),version:id(4)};
    const current={release:id(1),version:id(2)};
    validateRestore(restore,current);
    for(const status of [null,{...current,release:id(5)},{...current,version:id(5)}]){
        assert.throws(()=>validateRestore(restore,status), /has changed/);
    }
    for (const change of [{target:id(1)},{version:"latest"},{expected_version:undefined}]){
        assert.throws(()=>validateRestore({...restore,...change},current), /Invalid rollback/);
    }
});

test("only selected GitHub secrets reach their respective services",async()=>{
    const {serviceEnvironment,runtimeBindings}=await import("./deploy.mjs");
    const {containerEnvironment}=await import("./proxy.mjs");
    const id="A".repeat(32)+"_";
    const env={LP_VALUE_0:"first\nvalue", LP_VALUE_1:"second",LP_VALUE_2:"unused",CLOUDFLARE_API_TOKEN:"provider"};
    const runtime=serviceEnvironment({services,variables:[id+"0_DATABASE_URL",id+"1_DATABASE_URL",""]},env);
    assert.equal(runtime[0].DATABASE_URL,"first\nvalue");
    assert.equal(runtime[1].DATABASE_URL,"second");
    assert.deepEqual(Object.keys(env),["CLOUDFLARE_API_TOKEN"]);
    assert.ok(!JSON.stringify(runtime).includes("provider"));
    assert.ok(!JSON.stringify(runtime).includes("unused"));
    const routing={};
    const bindings=runtimeBindings(routing,runtime);
    assert.ok(!JSON.stringify(routing).includes("first"));
    const worker={ROUTING:routing,...bindings};
    assert.deepEqual({...containerEnvironment(worker,0)},{DATABASE_URL:"first\nvalue"});
    assert.deepEqual({...containerEnvironment(worker,1)},{DATABASE_URL:"second"});
    assert.throws(()=>containerEnvironment({ROUTING:routing},0),/Missing service secret/);
    assert.deepEqual(containerEnvironment({ROUTING:{},RUNTIME:'{"0":{"BASE_URL":"host"}}'},0),{BASE_URL:"host"});
    for(const key of ["0_PORT","1_LAUNCHPAD_RELEASE","0_CLOUDFLARE_API_TOKEN","0_bad","2_UNDEFINED","0_X\nY"]){
        assert.throws(()=>serviceEnvironment({services,variables:[id+key]},{LP_VALUE_0:"private"}),err=>!err.message.includes("private"));
    }
    assert.throws(()=>serviceEnvironment({services,variables:[id+"0_MISSING"]},{}),/Missing/);
    assert.throws(()=>serviceEnvironment({services,variables:[id+"0_TOO_BIG"]},{LP_VALUE_0:"x".repeat(5001)}),/oversized/);
    assert.throws(()=>serviceEnvironment({services,variables:[id+"0_KEY",id+"0_KEY"]},{LP_VALUE_0:"one",LP_VALUE_1:"two"}),/duplicate/);
});
