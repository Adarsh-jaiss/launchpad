// No authentication, tenancy, health or job state is cached at the edge.
const types = {css:"text/css",js:"text/javascript",png:"image/png",jpg:"image/jpeg",jpeg:"image/jpeg",webp:"image/webp",woff2:"font/woff2",ico:"image/x-icon",avif:"image/avif",svg:"image/svg+xml"};
const limit = 1024 * 1024;

export function containerEnvironment(env,index) {
    const names=env.ROUTING.runtimeKeys;
    if(!names)return JSON.parse(env.RUNTIME || "{}")[index] || {};
    const values=Object.create(null);
    for(const [name,binding] of Object.entries(names[index] || {})) {
        if(!/^LP_RUNTIME_\d+$/.test(binding) || typeof env[binding]!=="string")throw new Error("Missing service secret");
        values[name]=env[binding];
    }
    return values;
}

export function selectService(services,path) {
    let index = 0;
    services.forEach(({prefix},i) => {
        if ((path === prefix || path.startsWith(prefix + "/")) && prefix.length > services[index].prefix.length) index = i;
    });
    return index;
}
function forwarded(request, prefix) {
    const url = new URL(request.url);
    if (prefix !== "/") url.pathname = url.pathname.slice(prefix.length) || "/";
    const result = new Request(url, request);
    for (const key of ["forwarded","x-forwarded-host","x-forwarded-for","x-forwarded-prefix","x-forwarded-proto"]) result.headers.delete(key);
    result.headers.set("x-forwarded-host", url.host);
    result.headers.set("x-forwarded-proto", url.protocol.slice(0,-1));
    if (prefix !== "/") result.headers.set("x-forwarded-prefix",prefix);
    return result;
}
async function cacheResponse(cache,key,response) {
    const length = Number(response.headers.get("content-length"));
    if (!length || length>limit || response.status!==200 || response.headers.has("set-cookie") || response.headers.has("vary")) return;
    const directives = response.headers.get("cache-control") || "";
    if (!/\bpublic\b/i.test(directives) || /private|no-store|no-cache|must-revalidate/i.test(directives)) return;
    const ttl = Math.min(300,Number(directives.match(/(?:^|,\s*)max-age=(\d+)/i)?.[1] || 0));
    if (ttl<60) return;
    const type = response.headers.get("content-type");
    if (!type || !/^(?:text\/(?:css|javascript)|application\/javascript|image\/(?:png|jpeg|webp|avif|x-icon)|font\/woff2)(;|$)/i.test(type)) return;
    const bytes = await response.clone().arrayBuffer();
    if (bytes.byteLength <= limit) await cache.put(key,bytes,{expirationTtl:ttl,metadata:{type}});
}
export async function proxy(request,env,ctx) {
    const {services,release,locationHint} = env.ROUTING;
    const url = new URL(request.url);
    // The first health probe can create the release's Durable Object.
    const stub = i => {
        const namespace=env["SERVICE_"+i];
        return locationHint ? namespace.get(namespace.idFromName(release),{locationHint}) : namespace.getByName(release);
    };
    const {pathname:path} = url;
    if (path === "/.well-known/launchpad") {
        if(request.method!=="GET")return new Response(null,{status:405});
        const checks = await Promise.all(services.map(async (service,i) => {
            try {
                const r = await stub(i).fetch(new Request(new URL(service.health,url.origin),{redirect:"manual",signal:AbortSignal.timeout(20000)}));
                await r.body?.cancel();
                return r.ok;
            } catch {return false;}
        }));
        return Response.json({release,version:env.VERSION.id,checks},{status:checks.every(Boolean)?200:503,headers:{"cache-control":"no-store"}});
    }
    const i=selectService(services,path);
    const ext = path.split(".").pop().toLowerCase();
    const assets = env.ASSETS && path.startsWith("/assets/");
    const key = release+":"+path;
    const useCache = env.CACHE && request.method==="GET" && !url.search &&
        !["authorization","cookie","range","if-none-match","if-modified-since"].some(k => request.headers.has(k)) &&
        (assets || path.startsWith("/static/")) && Object.hasOwn(types,ext) && path.length<=300 && ext!=="svg";
    if (useCache) {
        const hit=await env.CACHE.getWithMetadata(key,"arrayBuffer").catch(()=>null);
        if(hit?.value && hit.metadata?.type) return new Response(hit.value,{headers:{"content-type":hit.metadata.type,"cache-control":"public, max-age=60","x-content-type-options":"nosniff","x-launchpad-cache":"hit"}});
    }
    let res;
    if(assets) {
        if(!["HEAD","GET"].includes(request.method))return new Response(null,{status:405});
        if(!/^\/assets\/[a-zA-Z0-9._/-]+$/.test(path)||!Object.hasOwn(types,ext))return new Response(null,{status:404});
        const file=await env.ASSETS.get(release+"/"+path.slice(8));
        if(!file)return new Response(null,{status:404});
        res=new Response(request.method==="HEAD"?null:file.body,{headers:{"content-type":types[ext],"content-length":String(file.size),"cache-control":"public, max-age=60","etag":file.httpEtag,"content-security-policy":"default-src 'none'; style-src 'unsafe-inline'","x-content-type-options":"nosniff"}});
    } else {
        res = await stub(i).fetch(forwarded(request,services[i].prefix));
    }
    if(useCache)ctx.waitUntil(cacheResponse(env.CACHE,key,res).catch(()=>{}));
    return res;
}
