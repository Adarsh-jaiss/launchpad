import { DurableObject } from "cloudflare:workers";
import { proxy,containerEnvironment } from "./proxy.mjs";

export default {
    async fetch(request,env,ctx){
        try {return await proxy(request,env,ctx);}
        catch {return new Response("Service temporarily unavailable",{status:503,headers:{"retry-after":"5","cache-control":"no-store"}});}
    }
};

export class Application extends DurableObject {
    constructor(ctx,env){
        super(ctx,env);
        if(ctx.container.running)ctx.blockConcurrencyWhile(()=>ctx.container.setInactivityTimeout(180000));
    }
    async ready(){
        const instance=this.ctx.container;
        const config=this.env.ROUTING.services[this.index];
        if(!instance.running){
            const runtime=containerEnvironment(this.env,this.index);
            instance.start({image:instance.images.base,instance:"lite",enableInternet:true,
                env:{...runtime,PORT:String(config.port),LAUNCHPAD_RELEASE:this.env.ROUTING.release}});
            this.ctx.waitUntil(instance.monitor().catch(()=>{}));
        }
        await instance.setInactivityTimeout(180000);
        const port=instance.getTcpPort(config.port);
        for(let attempt=0;attempt<30;attempt++){
            try{
                const response=await port.fetch("http://container"+config.health,{redirect:"manual",signal:AbortSignal.timeout(1000)});
                await response.body?.cancel();
                if(response.ok)return port;
            } catch {}
            await new Promise(resolve=>setTimeout(resolve,350));
        }
        throw new Error("Readiness timeout");
    }
    async fetch(request){
        if (!this.ctx.container.running) this.port=undefined;
        if (!this.port) {
            this.starting??=this.ready().finally(()=>{this.starting=undefined;});
            this.port=await this.starting;
        }
        const port=this.port;
        const url=new URL(request.url);
        url.protocol="http:";
        url.host="container";
        const forwarded=new Request(url,request);
        forwarded.headers.delete("host");
        return port.fetch(forwarded);
    }
}
