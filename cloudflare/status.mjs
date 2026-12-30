import {get} from "node:https";
import {isIPv4} from "node:net";
import {pathToFileURL} from "node:url";
import {observeRelease} from "./deploy.mjs";
import {smoke} from "./smoke.mjs";

const origin="https://launchpad.sixteenlabs.space";

// The operator can test a published A record while local DNS is stale.
// Only the socket destination changes. Keep the hostname, SNI and certificate
// verification, never follow redirects, and never send credentials.
export function edgeProbe(ip,request=get){
    if(!isIPv4(ip))throw new Error("EDGE_IP must be an IPv4 address");
    return (url,{signal})=>new Promise((resolve,reject)=>{
        if(url.origin!==origin || url.username || url.password)throw new Error("Unexpected probe destination");
        const options={signal,family:4,agent:false,rejectUnauthorized:true,
            lookup:(_host,_opts,done)=>queueMicrotask(()=>done(null,ip,4))};
        request(url,options,res=>{
            const headers=new Headers();
            for(let i=0;i<res.rawHeaders.length;i+=2)headers.append(res.rawHeaders[i],res.rawHeaders[i+1]);
            const body=[204,205,304].includes(res.statusCode)?null:res;
            if(!body)res.resume();
            resolve(new Response(body,{status:res.statusCode,headers}));
        }).on("error",reject);
    });
}

export async function verifyHost(expected,send=fetch){
    const status=await observeRelease(origin+"/.well-known/launchpad",1,expected,send);
    console.log("Healthy release",status.release,"Worker",status.version);
    await smoke(origin,send);
}

if(process.argv[1] && import.meta.url===pathToFileURL(process.argv[1]).href){
    const {EDGE_IP,EXPECTED_VERSION,EXPECTED_RELEASE}=process.env;
    try {
        if(EDGE_IP)console.log("Testing a specific edge IP. Local DNS will remain unverified.");
        await verifyHost({version:EXPECTED_VERSION,release:EXPECTED_RELEASE},EDGE_IP?edgeProbe(EDGE_IP):fetch);
        if(EDGE_IP)console.log("HTTPS, application and OAuth redirect checks passed at the specified edge IP.");
    } catch(err) {
        console.error(err.message);
        process.exitCode=1;
    }
}
