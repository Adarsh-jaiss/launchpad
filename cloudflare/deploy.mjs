// Runs in a trusted checkout. No shell interpolation or user-supplied Wrangler flags.
import {execFileSync} from "node:child_process";
import {randomUUID} from "node:crypto";
import {mkdtempSync,readFileSync,writeFileSync,realpathSync,existsSync,readdirSync,rmSync,copyFileSync} from "node:fs";
import {join,resolve,relative} from "node:path";
import {tmpdir} from "node:os";
import {fileURLToPath} from "node:url";
import {setTimeout as delay} from "node:timers/promises";
const uuid=/^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$/;
function check(test,message){if(!test) throw new Error(message);}
const kit=fileURLToPath(new URL(".",import.meta.url));
// Only the local self-hosting entry point can pass a custom domain. A
// repository workflow's project JSON cannot change the public hostname.
export function validate(p,domain=""){
    if(domain) check(typeof domain==="string" && domain.length<=253 && domain.split(".").length>=3 &&
        domain.split(".").every(part=>/^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(part)) &&
        /[a-z]$/.test(domain) && !domain.endsWith(".workers.dev"),"Invalid custom hostname");
    check(/^[a-f0-9]{32}$/.test(p.account)&&/^[a-z][a-z0-9-]{1,50}[a-z0-9]$/.test(p.name)&&(domain || (typeof p.subdomain==="string" && /^[a-z0-9][a-z0-9-]{0,61}[a-z0-9]$/.test(p.subdomain))),"Invalid account or Worker name");
    if (!domain && process.env.GITHUB_REPOSITORY_ID) check(p.name.startsWith("lp-"+process.env.GITHUB_REPOSITORY_ID+"-"),"Project does not belong to this repository");
    check(Array.isArray(p.services)&&p.services.length>=1&&p.services.length<=6&&p.services[0].prefix==="/","Configure one root service and up to five others");
    const prefixes=new Set();
    for(const s of p.services){
        check((s.directory==="."||/^[a-zA-Z0-9_-]+(\/[a-zA-Z0-9_-]+)*$/.test(s.directory)) && Number.isInteger(s.port)&&s.port>0&&s.port<65536,"Invalid build context or port");
        for(const path of [s.prefix,s.health])check(/^\/([a-zA-Z0-9_-]+(\/[a-zA-Z0-9_-]+)*)?$/.test(path),"Invalid HTTP path");
        check(!prefixes.has(s.prefix)&&!(p.storage&&/^\/assets(\/|$)/.test(s.prefix)),"Ambiguous routing");
        prefixes.add(s.prefix);
    }
}
export function config(p,release,dir,namespace,bucket,domain=""){
    validate(p,domain);
    const cfg={name:p.name,account_id:p.account,main:"entry.mjs",compatibility_date:"2026-10-01",workers_dev:true,preview_urls:false,
        exports:{},durable_objects:{bindings:[]},containers:[],version_metadata:{binding:"VERSION"},
        vars:{ROUTING:{release,services:p.services.map(({prefix,port,health})=>({prefix,port,health}))}}};
    if(domain) {
        cfg.workers_dev=false;
        cfg.routes=[{pattern:domain,custom_domain:true}];
        // This host uses Neon in Singapore. Other projects keep their own routing.
        if(domain==="launchpad.sixteenlabs.space") {
            cfg.placement={region:"aws:ap-southeast-1"};
            cfg.vars.ROUTING.locationHint="apac-se";
        }
    }
    if(p.cache)cfg.kv_namespaces=[{binding:"CACHE",id:namespace}];
    if(p.storage)cfg.r2_buckets=[{binding:"ASSETS",bucket_name:bucket}];
    for(const [i,s] of p.services.entries()){
        const name="Service"+i;
        const ctx=realpathSync(s.directory);
        const file=realpathSync(join(ctx,"Dockerfile"));
        check(ctx===resolve(s.directory)&&file===join(ctx,"Dockerfile"),"Symbolic build paths are not allowed");
        cfg.containers.push({class_name:name,scheduling_policy:"durable_object",images:{base:{dockerfile:relative(dir,file),build_context:relative(dir,ctx)}}});
        cfg.exports[name]={type:"durable-object",storage:"sqlite"};
        cfg.durable_objects.bindings.push({name:"SERVICE_"+i,class_name:name});
    }
    return cfg;
}
export function entry(count){
    let js='import worker, {Application} from "./worker.mjs";\nexport default worker;\n';
    for(let i=0;i<count;i++)js+="export class Service"+i+" extends Application { index = "+i+"; }\n";
    return js;
}
export function validateRestore(restore, current){
    check([restore.version,restore.target,restore.expected,restore.expected_version].every(id=>typeof id==="string" && uuid.test(id))
        && restore.expected!==restore.target,"Invalid rollback");
    check(current?.release===restore.expected && current.version===restore.expected_version,"Current release or Worker version has changed");
}
// Only publish identifiers that match the release format. Unexpected response
// bodies and exception messages may contain sensitive or user-controlled text.
export async function observeRelease(endpoint,count,expected={},send=fetch){
    let res;
    try {
        res=await send(new URL(endpoint),{redirect:"manual",signal:AbortSignal.timeout(25000)});
    } catch(err) {
        const code=err.cause?.code || err.code;
        if(["ENOTFOUND","EAI_AGAIN","ENODATA"].includes(code))
            throw new Error("DNS lookup failed ("+code+") for "+new URL(endpoint).hostname);
        if(/^(?:CERT_|ERR_TLS_|ERR_SSL_|UNABLE_TO_VERIFY_|UNABLE_TO_GET_ISSUER_|DEPTH_ZERO_|SELF_SIGNED_)/.test(code))
            throw new Error("TLS verification failed for "+new URL(endpoint).hostname);
        if(err.name==="TimeoutError" || ["ETIMEDOUT","UND_ERR_CONNECT_TIMEOUT"].includes(code))
            throw new Error("HTTPS probe timed out");
        if(["EPERM","EACCES"].includes(code))throw new Error("Local network policy denied the HTTPS connection");
        throw new Error("HTTPS connection failed");
    }
    const http="HTTP "+res.status;
    if(res.status!==200 && res.status!==503){
        await res.body?.cancel();
        throw new Error(http+" from the release endpoint");
    }
    const data=await res.json().catch(()=>null);
    check(data && typeof data.release==="string" && uuid.test(data.release)
        && typeof data.version==="string" && uuid.test(data.version),http+" missing valid release or Worker version metadata");
    const identity=http+" release "+data.release+" Worker "+data.version;
    check(!expected.release || data.release===expected.release,identity+" does not match the expected release");
    check(!expected.version || data.version===expected.version,identity+" does not match the expected Worker version");
    check(Array.isArray(data.checks) && data.checks.length===count && count>0,identity+" has an invalid service count");
    const failed=data.checks.flatMap((ok,i)=>ok===true?[]:["Service"+i]);
    check(!failed.length,identity+" failed readiness for "+failed.join(", "));
    check(res.ok,identity+" is unavailable");
    return data;
}
// Values are supplied by the GitHub environment only. Never forward the
// individual action inputs to Wrangler, Docker or the build context.
export function serviceEnvironment(project,env) {
    const runtime=Object.create(null);
    const names=project.variables ?? [];
    check(Array.isArray(names) && names.length<=32,"Invalid variable list");
    for(let i=0;i<32;i++) {
        const value=env["LP_VALUE_"+i];
        delete env["LP_VALUE_"+i];
        if(i>=names.length || names[i]==="")continue;
        const match=typeof names[i]==="string" && /^[A-F0-9]{32}_([0-5])_([A-Z][A-Z0-9_]{0,63})$/.exec(names[i]);
        check(match && project.services[Number(match[1])],"Invalid service variable");
        const [,index,name]=match;
        check(!/^(PORT$|LAUNCHPAD_|CLOUDFLARE_)/.test(name),"Reserved service variable");
        const target=runtime[index]??=Object.create(null);
        check(!Object.hasOwn(target,name) && typeof value==="string" && value.length>0 && Buffer.byteLength(value)<=5000,"Missing, duplicate or oversized GitHub environment secret");
        target[name]=value;
    }
    return runtime;
}
// Give each managed value its own Worker secret. The public routing
// configuration contains only the service, variable name and binding name.
export function runtimeBindings(routing,runtime) {
    const bindings={RUNTIME:"{}"};
    routing.runtimeKeys={};
    let slot=0;
    for(const [index,values] of Object.entries(runtime)) {
        const names=routing.runtimeKeys[index]={};
        for(const [name,value] of Object.entries(values)) {
            names[name]="LP_RUNTIME_"+slot++;
            bindings[names[name]]=value;
        }
    }
    return bindings;
}
export async function deploy(hosting){
    const p=hosting?.project ?? JSON.parse(process.env.LP_PROJECT || readFileSync("cloudflare/project.json","utf8"));
    const domain=hosting?.domain || "";
    const runtime=hosting?.runtime ?? serviceEnvironment(p,process.env);
    validate(p,domain);
    const release=hosting ? randomUUID() : process.env.LP_RELEASE || randomUUID();
    const restore=hosting ? null : JSON.parse(process.env.LP_RESTORE || "null");
    check(uuid.test(release),"Invalid release ID");
    const dir=realpathSync(mkdtempSync(join(tmpdir(),"launchpad-")));
    const token=process.env.CLOUDFLARE_API_TOKEN;
    const checkWorker=process.argv.includes("--check-worker");
    const dry=checkWorker||process.argv.includes("--dry-run");
    const endpoint="https://"+(domain || p.name+"."+p.subdomain+".workers.dev")+"/.well-known/launchpad";
    function wrangler(...args){
        const env={...process.env,CLOUDFLARE_ACCOUNT_ID:p.account,WRANGLER_SEND_METRICS:"false"};
        delete env.LAUNCHPAD_RUNTIME;
        execFileSync(process.env.WRANGLER || "wrangler",args,{cwd:dir,env,stdio:"inherit"});
    }
    async function api(path,method="GET",body){
        const res=await fetch("https://api.cloudflare.com/client/v4/accounts/"+p.account+path,{method,redirect:"error",headers:{Authorization:"Bearer "+token,"Content-Type":"application/json"},body:body&&JSON.stringify(body),signal:AbortSignal.timeout(30000)});
        const data=await res.json();
        check(res.ok&&data.success,"Cloudflare rejected "+method+" "+path+" ("+res.status+")");
        return data;
    }
    try {
        if(!dry){
            check(token,"CLOUDFLARE_API_TOKEN required");
            if(!domain)check((await api("/workers/subdomain")).result.subdomain===p.subdomain,"Wrong workers.dev subdomain");
        }
        if(restore){
            check(!dry,"Rollback requires live verification");
            validateRestore(restore,await observeRelease(endpoint,p.services.length));
            wrangler("rollback",restore.version,"--name",p.name,"-y","--message","Launchpad restore "+release);
        }else{
            const bucket=p.name+"-assets";
            const cfg=config(p,release,dir,"0".repeat(32),bucket,domain);
            for(const file of ["worker.mjs","proxy.mjs"])copyFileSync(join(kit,file),join(dir,file));
            writeFileSync(join(dir,"entry.mjs"),entry(p.services.length));
            for(const [index,values] of Object.entries(runtime)){
                check(/^[0-5]$/.test(index)&&p.services[index]&&values&&typeof values==="object"&&Object.values(values).every(v=>typeof v==="string"),"Invalid service environment");
            }
            if(!dry&&p.cache){
                const title=p.name+"-cache";
                let found;
                for(let page=1;;page++){
                    const data=await api("/storage/kv/namespaces?per_page=100&page="+page);
                    found=data.result.find(item=>item.title===title);
                    if(found||data.result.length<100)break;
                }
                cfg.kv_namespaces[0].id=(found || (await api("/storage/kv/namespaces","POST",{title})).result).id;
            }
            if(!dry&&p.storage){
                let cursor="";
                let exists=false;
                do{
                    const data=await api("/r2/buckets?per_page=100"+(cursor?"&cursor="+encodeURIComponent(cursor):""));
                    exists=data.result.buckets.some(b=>b.name===bucket);
                    cursor=data.result_info?.cursor;
                }while(cursor&&!exists);
                if(!exists)await api("/r2/buckets","POST",{name:bucket});
                if(existsSync("launchpad-public")){
                    const folder=resolve("launchpad-public");
                    check(folder===realpathSync(folder),"Invalid asset root");
                    for(const entry of readdirSync(folder,{recursive:true,withFileTypes:true})){
                        check(!entry.isSymbolicLink(),"Asset symlinks are not allowed");
                        if(!entry.isFile())continue;
                        const file=join(entry.parentPath,entry.name);
                        const path=relative(folder,file);
                        check(/^[a-zA-Z0-9._/-]+\.(css|js|png|jpg|jpeg|webp|woff2|ico|avif|svg)$/.test(path)&&!path.split("/").some(part=>part.startsWith(".")),"Unexpected public asset");
                        wrangler("r2","object","put",bucket+"/"+release+"/"+path,"--remote","--file",file);
                    }
                }
            }
            if(checkWorker)for (const c of cfg.containers)c.images.base={image:"registry.cloudflare.com/"+p.account+"/fixture@sha256:"+"a".repeat(64)};
            const bindings=hosting?{RUNTIME:JSON.stringify(runtime)}:runtimeBindings(cfg.vars.ROUTING,runtime);
            writeFileSync(join(dir,"wrangler.json"),JSON.stringify(cfg));
            writeFileSync(join(dir,"runtime.json"),JSON.stringify(bindings),{mode:0o600});
            wrangler("deploy","--config","wrangler.json","--secrets-file","runtime.json",...(dry?["--dry-run"]:[]));
            if(dry)return;
        }
        const expected={release:restore?.target||release,version:restore?.version};
        console.log("Checking",endpoint,"for release",expected.release);
        let last;
        for(let i=0;i<40;i++){
            try {
                const status=await observeRelease(endpoint,p.services.length,expected);
                console.log("Verified",endpoint,status.version,status.release);return;
            } catch(err) {
                if(last!==err.message || (i+1)%10===0)console.warn("Probe",i+1,"of 40:",err.message);
                last=err.message;
            }
            if(i<39)await delay(7500);
        }
        throw new Error("Deployment unverified at "+endpoint+" — "+last);
    }finally{rmSync(dir,{recursive:true,force:true});}
}
if(resolve(process.argv[1]||"")===fileURLToPath(import.meta.url))deploy().catch(e=>{console.error(e instanceof SyntaxError?"Invalid configuration JSON":e.message);process.exitCode=1});
