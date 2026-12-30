import {execFileSync} from "node:child_process";
import {pathToFileURL} from "node:url";
import {deploy, validate} from "./deploy.mjs";
import {smoke} from "./smoke.mjs";

const runtimeKeys=["GITHUB_OWNER_ID","GITHUB_CLIENT_ID","GITHUB_CLIENT_SECRET","DATABASE_URL","SESSION_SECRET","ENCRYPTION_KEY"];

export function settings(e,dry=false) {
    const domain=e.LAUNCHPAD_DOMAIN || "";
    if(!dry) {
        const fields=["CLOUDFLARE_ACCOUNT_ID","CLOUDFLARE_API_TOKEN","LAUNCHPAD_NAME",...runtimeKeys];
        if(!domain) fields.push("WORKERS_SUBDOMAIN");
        const missing=fields.filter(key=>!e[key]?.trim());
        if(missing.length)throw new Error("Missing "+missing.join(", "));
        let db;
        try { db=new URL(e.DATABASE_URL); }
        catch { throw new Error("Invalid DATABASE_URL"); }
        if(!["postgres:","postgresql:"].includes(db.protocol) || !db.hostname ||
           ["localhost","127.0.0.1","[::1]"].includes(db.hostname) ||
           db.searchParams.getAll("sslmode").join()!=="verify-full" || db.searchParams.has("host"))
            throw new Error("Use a remote, TLS-verified PostgreSQL URL");
        for(const key of ["ENCRYPTION_KEY","SESSION_SECRET"]) {
            const bytes=Buffer.from(e[key],"base64");
            if(bytes.length!==32 || bytes.toString("base64")!==e[key]) throw new Error("Invalid "+key);
        }
        if(e.SESSION_SECRET===e.ENCRYPTION_KEY||!/^[1-9][0-9]*$/.test(e.GITHUB_OWNER_ID)||
            BigInt(e.GITHUB_OWNER_ID)>9223372036854775807n) throw new Error("Check owner ID and independent keys");
    }
    const project={name:e.LAUNCHPAD_NAME || "lp-staging",account:dry?"0".repeat(32):e.CLOUDFLARE_ACCOUNT_ID,
        subdomain:domain?"":dry?"sample":e.WORKERS_SUBDOMAIN,cache:true,storage:true,
        services:[{prefix:"/",directory:".",health:"/readyz",port:8080}]};
    validate(project,domain);
    const base="https://"+(domain || project.name+"."+project.subdomain+".workers.dev");
    const app={BASE_URL:base,PRODUCTION:"true",GITHUB_AUTH_MODE:"oauth",SESSION_MAX_AGE:"28800"};
    if(!dry)for (const key of runtimeKeys) app[key]=e[key];
    return {domain,project,base,runtime:{0:app}};
}

// Only query Cloudflare's API. Never replace an unrelated Worker or DNS record.
export async function checkDomain({domain,project},token,send=fetch) {
    if(!domain)return;
    validate(project,domain);
    const zone=domain.slice(domain.indexOf(".")+1);
    const account="/accounts/"+project.account;
    async function read(path,allowMissing=false) {
        const response=await send("https://api.cloudflare.com/client/v4"+path,{
            headers:{Authorization:"Bearer "+token},redirect:"error",signal:AbortSignal.timeout(20000)
        });
        if(allowMissing && response.status===404)return null;
        if(allowMissing && response.ok)throw new Error("Worker name already in use. Choose an unused LAUNCHPAD_NAME.");
        if(!response.ok)throw new Error("Cloudflare domain preflight failed (HTTP "+response.status+"). Check zone, DNS and Workers permissions.");
        const data=await response.json();
        if(!data.success || !Array.isArray(data.result) || data.result_info?.total_pages>1)
            throw new Error("Cloudflare could not confirm an unambiguous domain mapping");
        return data.result;
    }
    const zones=await read("/zones?name="+zone+"&account.id="+project.account+"&status=active");
    const z=zones[0];
    if(zones.length!==1 || z.name!==zone || z.status!=="active" || z.account?.id!==project.account || !/^[a-f0-9]{32}$/.test(z.id))
        throw new Error("No matching active Cloudflare zone for "+zone);
    const bindings=await read(account+"/workers/domains?hostname="+domain);
    if(bindings.length) {
        if(bindings.length!==1 || bindings[0].hostname!==domain || bindings[0].zone_id!==z.id || bindings[0].service!==project.name)
            throw new Error("Custom domain already belongs to another Worker");
        return;
    }
    const records=await read("/zones/"+z.id+"/dns_records?name="+domain);
    if(records.length)throw new Error("Existing DNS records found for "+domain+". No changes made.");
    await read(account+"/workers/scripts/"+project.name+"/settings",true);
}

async function main(){
    const dry=process.argv.includes("--check-worker");
    const hosting=settings(process.env,dry);
    for(const key of runtimeKeys)delete process.env[key];
    console.log("Launchpad origin",hosting.base);
    if(!dry) {
        await checkDomain(hosting,process.env.CLOUDFLARE_API_TOKEN);
        execFileSync("docker",["info","--format","{{.ServerVersion}}"],{stdio:"inherit"});
        execFileSync(process.env.WRANGLER || "wrangler",["--version"],{stdio:"inherit"});
    }
    if(process.argv.includes("--preflight"))return;
    await deploy(hosting);
    if(!dry && !process.argv.includes("--dry-run"))await smoke(hosting.base);
}
if(process.argv[1] && import.meta.url===pathToFileURL(process.argv[1]).href) {
    main().catch(err=>{
        console.error(err instanceof SyntaxError ? "Invalid Cloudflare response or configuration" : err.message);
        process.exitCode=1;
    });
}
