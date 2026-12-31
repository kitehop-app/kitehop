import test from 'node:test'
import assert from 'node:assert/strict'
import {setImmediate as drain} from 'node:timers/promises'
import {get,action} from './api.ts'
import {localSwitch} from './clipboard.ts'

const off={enabled:false,available:true,problem:false}
const on={...off,enabled:true}
function fixture(t,path='clipboard'){
  const relay=localSwitch({get,action},path)
  const requests=[]
  const old=Object.getOwnPropertyDescriptor(navigator,'clipboard')
  let accessed=false
  Object.defineProperty(navigator,'clipboard',{configurable:true,get(){accessed=true;throw Error('Unexpected clipboard access')}})
  t.mock.method(globalThis,'fetch',async (url,{method,signal,body})=>{
    const {promise,resolve}=Promise.withResolvers()
    requests.push({url,method,body,signal,reply:(value,status=200)=>resolve(Response.json(value,{status}))})
    return promise
  })
  const watch=()=>{
    const stop=relay.subscribe(()=>{})
    t.after(stop)
    return stop
  }
  t.after(()=>{
    if(old)Object.defineProperty(navigator,'clipboard',old)
    else delete navigator.clipboard
    assert.equal(accessed,false)
    for(const r of requests)assert.equal(r.url,'/api/'+path)
  })
  return {relay,requests,watch}
}

test('both controls share only a device preference, never a clipboard payload',async t=>{
  const {relay,requests,watch}=fixture(t)
  assert.equal(requests.length,0)
  const close=watch(),leave=watch()
  assert.equal(requests.length,1)
  await relay.change(true)
  assert.equal(requests.length,1)
  requests[0].reply(off)
  await drain()
  assert.deepEqual(relay.read().setting,off)
  const save=relay.change(true)
  assert.equal(relay.read().saving,true)
  assert.equal(relay.read().setting.enabled,false)
  close()
  leave()
  assert.equal(requests[1].signal.aborted,false)
  const reopened=watch()
  await relay.change(true)
  assert.equal(requests.length,2)
  requests[1].reply(on)
  await save
  assert.deepEqual(relay.read().setting,on)
  requests[2].reply({...on,problem:true})
  await drain()
  assert.equal(relay.read().setting.problem,true)
  const disable=relay.change(false)
  requests[3].reply(off)
  await disable
  assert.deepEqual(relay.read().setting,off)
  reopened()
  assert.equal(requests[4].signal.aborted,true)
  assert.deepEqual(requests.map(r=>[r.method,r.body]),[
    ['GET',undefined],['POST','{"enabled":true}'],['GET',undefined],['POST','{"enabled":false}'],['GET',undefined],
  ])
  assert.deepEqual(relay.read(),{})
})

test('an unavailable or malformed response never enables the switch',async t=>{
  const {relay,requests,watch}=fixture(t)
  for(const value of [{...off,available:false},null,{}, {enabled:'false',available:true,problem:false}, {available:true,enabled:true}]){
    const close=watch()
    requests.at(-1).reply(value)
    await drain()
    if(value?.available===false)assert.equal(relay.read().setting.available,false)
    else assert.equal(relay.read().error,'load')
    await relay.change(true)
    close()
  }
  assert.equal(requests.filter(r=>r.method==='POST').length,0)
})

test('an earlier refresh cannot overwrite a save, and failures recheck the real setting',async t=>{
  const {relay,requests,watch}=fixture(t)
  watch()
  requests[0].reply(off)
  await drain()
  const enable=relay.change(true)
  requests[1].reply(on)
  await enable
  const disable=relay.change(false)
  assert.equal(requests[2].signal.aborted,true)
  requests[3].reply(off)
  await disable
  requests[2].reply(on)
  await drain()
  assert.deepEqual(relay.read().setting,off)
  requests[4].reply(on)
  await drain()
  assert.deepEqual(relay.read().setting,on)
  for(const status of [200,503]){
    const change=relay.change(false)
    requests.at(-1).reply(on,status)
    await change
    assert.equal(relay.read().error,'save')
    assert.equal(requests.at(-1).method,'GET')
    requests.at(-1).reply(on)
    await drain()
    assert.equal(relay.read().setting.enabled,true)
    assert.equal(relay.read().error,'save')
  }
})

test('an abandoned read cannot repopulate a reopened panel',async t=>{
  const {relay,requests,watch}=fixture(t)
  const close=watch()
  close()
  assert.equal(requests[0].signal.aborted,true)
  watch()
  requests[1].reply(off)
  await drain()
  requests[0].reply(on)
  await drain()
  assert.deepEqual(relay.read().setting,off)
})

test('older webviews can load and save without AbortSignal helpers',async t=>{
  const helpers=['any','timeout']
  for(const name of helpers){
    const descriptor=Object.getOwnPropertyDescriptor(AbortSignal,name)
    Object.defineProperty(AbortSignal,name,{configurable:true,value:undefined})
    t.after(()=>Object.defineProperty(AbortSignal,name,descriptor))
  }
  const {relay,requests,watch}=fixture(t)
  watch()
  requests[0].reply(off)
  await drain()
  assert.deepEqual(relay.read().setting,off)
  const save=relay.change(true)
  requests[1].reply(on)
  await save
  assert.deepEqual(relay.read().setting,on)
})

test('changing the screenshot shortcut never writes the relay setting',async t=>{
  const {relay,requests,watch}=fixture(t,'capture-key')
  const leave=watch()
  requests[0].reply({...on,problem:true})
  await drain()
  assert.equal(relay.read().setting.problem,true)
  const disabling=relay.change(false)
  assert.equal(requests[1].method,'POST')
  assert.deepEqual(JSON.parse(requests[1].body),{enabled:false})
  leave()
  watch()
  assert.equal(requests.length,2)
  requests[1].reply(off)
  await disabling
  requests[2].reply(off)
  await drain()
  assert.deepEqual(relay.read().setting,off)
})

test('a failed shortcut save reloads the effective state and permits another change',async t=>{
  const {relay,requests,watch}=fixture(t,'capture-key')
  const leave=watch()
  requests[0].reply(on)
  await drain()
  const change=relay.change(false)
  requests[1].reply({},503)
  await change
  requests[2].reply(on)
  await drain()
  assert.equal(relay.read().error,'save')
  assert.deepEqual(relay.read().setting,on)
  assert.ok(!relay.read().saving)
  const retry=relay.change(false)
  requests[3].reply(off)
  await retry
  requests[4].reply(off)
  await drain()
  assert.deepEqual(relay.read().setting,off)
  assert.equal(relay.read().error,undefined)
  leave()
  watch()
  requests[5].reply(off)
  await drain()
  assert.deepEqual(relay.read().setting,off)
})

test('an unsuccessful read after a failed shortcut save offers no stale switch',async t=>{
  const {relay,requests,watch}=fixture(t,'capture-key')
  watch()
  requests[0].reply(on)
  await drain()
  const change=relay.change(false)
  requests[1].reply({},503)
  await change
  requests[2].reply({},503)
  await drain()
  assert.deepEqual(relay.read(),{error:'load'})
})
