import {execFileSync} from "node:child_process";
import {fileURLToPath} from "node:url";
const dry=process.argv.includes("--check-worker");
const e=process.env;
const required=["CLOUDFLARE_ACCOUNT_ID","CLOUDFLARE_API_TOKEN","WORKERS_SUBDOMAIN","LAUNCHPAD_NAME","GITHUB_OWNER_ID","GITHUB_CLIENT_ID","GITHUB_CLIENT_SECRET","DATABASE_URL","SESSION_SECRET","ENCRYPTION_KEY"];
if(!dry) {
    for (const key of required) if(!e[key]) throw new Error("Missing "+key);
    let db;
    try { db=new URL(e.DATABASE_URL); }
    catch { throw new Error("Invalid DATABASE_URL"); }
    if(!["postgres:","postgresql:"].includes(db.protocol)||db.searchParams.get("sslmode")!=="verify-full")throw new Error("Use a remote, TLS-verified PostgreSQL URL");
    for(const key of ["ENCRYPTION_KEY","SESSION_SECRET"])if(Buffer.from(e[key],"base64").length!==32)throw new Error("Invalid "+key);
    if(e.SESSION_SECRET===e.ENCRYPTION_KEY||!/^[1-9][0-9]*$/.test(e.GITHUB_OWNER_ID))throw new Error("Check owner ID and independent keys");
}
const project={name:dry?"lp-staging":e.LAUNCHPAD_NAME,account:dry?"0".repeat(32):e.CLOUDFLARE_ACCOUNT_ID,subdomain:dry?"sample":e.WORKERS_SUBDOMAIN,
    cache:true,storage:true,services:[{prefix:"/",directory:".",health:"/readyz",port:8080}]};
const base="https://"+project.name+"."+project.subdomain+".workers.dev";
const runtime={BASE_URL:base,PRODUCTION:"true",GITHUB_AUTH_MODE:"oauth",SESSION_MAX_AGE:"28800"};
if(!dry)for (const key of required.slice(4)) runtime[key]=e[key];
const env={...e,LP_PROJECT:JSON.stringify(project),LP_RESTORE:"null",LAUNCHPAD_RUNTIME:JSON.stringify({0:runtime})};
for(const key of required.slice(4))delete env[key];
execFileSync(process.execPath,[fileURLToPath(new URL("./deploy.mjs",import.meta.url)),...(dry?["--check-worker"]:[])],{env,stdio:"inherit"});
if(!dry) {
    const {smoke}=await import("./smoke.mjs");
    await smoke(base);
}
