import assert from "node:assert/strict";
import {EventEmitter} from "node:events";
import {Readable} from "node:stream";
import {test} from "node:test";
import {observeRelease} from "./deploy.mjs";
import {edgeProbe,verifyHost} from "./status.mjs";

const base="https://launchpad.sixteenlabs.space";
const endpoint=base+"/.well-known/launchpad";
const release="00000000-0000-0000-0000-000000000001";
const version="00000000-0000-0000-0000-000000000002";
const current={release,version,checks:[true]};

test("distinguish DNS, TLS, connection and timeout failures without logging exception text",async()=>{
    for(const [code,pattern] of [["ENOTFOUND",/DNS lookup/],["CERT_HAS_EXPIRED",/TLS/],
            ["ECONNREFUSED",/connection failed/],["ETIMEDOUT",/timed out/],["EPERM",/policy denied/]]){
        const send=async()=>{throw new Error("sensitive",{cause:{code}})};
        await assert.rejects(observeRelease(endpoint,1,{},send),err=>pattern.test(err.message)&&!err.message.includes("sensitive"));
    }
});

test("check the response, exact ids and every service before accepting a release",async()=>{
    const expect={release,version};
    const probe=res=>observeRelease(endpoint,1,expect,async()=>res);
    assert.deepEqual(await probe(Response.json(current)),current);
    await assert.rejects(probe(new Response("redirect",{status:302})),/HTTP 302/);
    await assert.rejects(probe(new Response("sensitive",{status:503})),/HTTP 503 missing/);
    await assert.rejects(probe(Response.json({...current,checks:[false]},{status:503})),/HTTP 503 .*Service0/);
    await assert.rejects(probe(Response.json(current,{status:503})),/unavailable/);
    await assert.rejects(probe(Response.json({...current,checks:[true,true]})),/service count/);
    await assert.rejects(probe(Response.json({...current,checks:["true"]})),/Service0/);
    await assert.rejects(probe(Response.json({...current,release:version})),/expected release/);
    await assert.rejects(probe(Response.json({...current,version:release})),/expected Worker version/);
    await assert.rejects(probe(Response.json({...current,version:"sensitive"})),err=>!err.message.includes("sensitive"));
});

test("stop before smoke checks when the active version differs",async()=>{
    let requests=0;
    await assert.rejects(verifyHost({version:release},async(url,opts)=>{
        requests++;
        assert.equal(url.href,endpoint);
        assert.equal(opts.redirect,"manual");
        return Response.json(current);
    }),/expected Worker version/);
    assert.equal(requests,1);
});

test("edge IP diagnostic keeps HTTPS verification, is bound to Launchpad and preserves individual cookies",async()=>{
    const ip="192.0.2.7";
    const send=edgeProbe(ip,(url,opts,receive)=>{
        assert.equal(url.origin,base);
        assert.equal(opts.rejectUnauthorized,true);
        assert.equal(opts.headers,undefined);
        opts.lookup(url.hostname,{},(err,address,family)=>{
            assert.equal(err,null);
            assert.equal(address,ip);
            assert.equal(family,4);
            const res=Readable.from([Buffer.from("ok")]);
            res.statusCode=200;
            res.rawHeaders=["Set-Cookie","a=1","Set-Cookie","b=2"];
            receive(res);
        });
        return new EventEmitter();
    });
    const res=await send(new URL(endpoint),{});
    assert.deepEqual(res.headers.getSetCookie(),["a=1","b=2"]);
    assert.equal(await res.text(),"ok");
    assert.throws(()=>edgeProbe("192.0.2.7:8080"),/IPv4/);
    for(const url of ["https://example.com/","http://launchpad.sixteenlabs.space","https://user@launchpad.sixteenlabs.space/"]){
        await assert.rejects(send(new URL(url),{}),/destination/);
    }
});
