import test from 'node:test'
import assert from 'node:assert/strict'
import {listRestores,restoreNotice,reviseRestore,submitRestore} from './api.ts'

const device='a'.repeat(64),replacement='b'.repeat(64),previous='c'.repeat(64),other='d'.repeat(64)
const base={id:'1'.repeat(32),device,name:'',primary:true,grouped:true,pending:false}
const first={id:'2'.repeat(32),name:'Home'},second={id:'3'.repeat(32),name:'Home'}
const status={id:device,devices:[replacement,previous,other].map(id=>({id,name:'Phone',current:true,online:id===replacement}))}
const choose={state:'choose',replacement,options:[{device:previous,chats:[first,second]},{device:other}]}
const choice={previous,chats:[second.id]}
const signal=new AbortController().signal
const path='/api/chats/'+base.id+'/restore'

test('only an explicit local added event names the replacement',()=>{
  const event={type:'added',id:replacement,name:'Phone',restore:true}
  assert.deepEqual(restoreNotice(event),{replacement})
  for(const patch of [{type:'joined'},{restore:false},{restore:undefined},{restore:'true'}]){
    assert.equal(restoreNotice({...event,...patch}),undefined)
  }
  assert.equal(restoreNotice({...event,error:'storage'}).error,'storage')
  assert.equal(restoreNotice({...event,id:undefined}).replacement,'')
})

test('restore requests are primary scoped, unique by ID, and never inferred from names',async t=>{
  let body={}
  t.mock.method(globalThis,'fetch',async (url,opts)=>{
    assert.equal(url,path)
    assert.equal(opts.method,'GET')
    return Response.json(body)
  })
  assert.deepEqual(await listRestores(base,signal),[])
  const progress={state:'attention',previous,replacement,reason:'storage',chats:[{...second,state:'waiting',reason:'replacement_offline'}]}
  for(const entry of [choose,progress,{state:'complete',replacement,previous},{state:'choose',replacement}]){
    body={requests:[entry]}
    assert.deepEqual(await listRestores(base,signal),[entry])
  }
  for(const bad of [
    null,[],{requests:null},{requests:[choose,choose]},
    ...[null,{...choose,replacement:device},{...choose,state:'unknown'},{...choose,options:[{device:replacement}]},
      {...choose,options:[...choose.options,{device:previous}]},{...choose,options:[{device:previous,chats:[first,first]}]},
      {...choose,options:[{device:previous,chats:[base]}]},{...progress,previous:replacement},{...progress,chats:[first]}]
      .map(row=>({requests:[row]}))
  ]){
    body=bad
    await assert.rejects(listRestores(base,signal),/service/)
  }
  await assert.rejects(listRestores({...base,primary:false},signal),/input/)
})

test('explicit choices send only checked local chat IDs, including an empty set',async t=>{
  const writes=[]
  t.mock.method(globalThis,'fetch',async (url,opts)=>{
    assert.equal(url,path)
    assert.equal(opts.method,'POST')
    writes.push(JSON.parse(opts.body))
    return Response.json({})
  })
  await submitRestore(base,status,choose,choice,signal)
  await submitRestore(base,status,choose,{previous:other,chats:[]},signal)
  for(const state of ['choose','complete'])await submitRestore(base,status,{...choose,state},undefined,signal)
  assert.deepEqual(writes,[{device,replacement,previous,chats:[second.id]},{device,replacement,previous:other,chats:[]},
    {device,replacement,dismiss:true},{device,replacement,dismiss:true}])
})

test('stale device, online previous, offline replacement and out-of-scope choices cannot submit',async t=>{
  let calls=0
  t.mock.method(globalThis,'fetch',async ()=>{calls++;return Response.json({})})
  const online=id=>({...status,devices:status.devices.map(d=>d.id===id?{...d,online:!d.online}:d)})
  for(const s of [{...status,id:other},{...status,pending:true},{...status,removed:true},online(previous),online(replacement)]){
    await assert.rejects(submitRestore(base,s,choose,choice,signal),/rejoin_state/)
  }
  for(const bad of [{previous:other,chats:[first.id]},{previous:device,chats:[]},{previous,chats:[base.id]},{previous,chats:[first.id,first.id]}]){
    await assert.rejects(submitRestore(base,status,choose,bad,signal),/rejoin_state/)
  }
  for(const state of ['waiting','attention']){
    await assert.rejects(submitRestore(base,status,{...choose,state},undefined,signal),/rejoin_state/)
    await assert.rejects(submitRestore(base,status,{...choose,state},choice,signal),/rejoin_state/)
  }
  assert.equal(calls,0)
})

test('stopping targets only the confirmed, unfinished plan and never dismisses it',async t=>{
  const writes=[]
  t.mock.method(globalThis,'fetch',async (url,opts)=>{
    assert.equal(url,path)
    assert.equal(opts.method,'POST')
    writes.push(JSON.parse(opts.body))
    return Response.json({})
  })
  const stop={previous,stop:true}
  for(const state of ['waiting','attention']){
    const pending={state,replacement,previous}
    await submitRestore(base,status,pending,stop,signal)
    for(const wrong of [{previous:other,stop:true},{...stop,chats:[]},{...stop,stop:false}]){
      await assert.rejects(submitRestore(base,status,pending,wrong,signal),/rejoin_state/)
    }
  }
  for(const state of ['choose','complete']){
    await assert.rejects(submitRestore(base,status,{state,replacement,previous},stop,signal),/rejoin_state/)
  }
  assert.deepEqual(writes,[{device,replacement,previous,stop:true},{device,replacement,previous,stop:true}])
})

test('refreshing choices only subtracts invalid consent and never silently grants another chat',()=>{
  const selected=[second.id]
  const changed=chats=>({...choose,options:[{device:previous,chats}]})
  assert.equal(reviseRestore(status,changed([second,{...first,name:'Renamed'}]),previous,selected),undefined)
  assert.equal(reviseRestore(status,{...choose,options:choose.options.toReversed()},previous,selected),undefined)
  const revised=reviseRestore(status,changed([first]),previous,selected)
  assert.deepEqual(revised,{previous,chats:[]})
  assert.equal(reviseRestore(status,choose,previous,revised.chats),undefined)
  assert.deepEqual(reviseRestore(status,{...choose,options:[]},previous,selected),{previous:'',chats:[]})
  const nowOnline={...status,devices:status.devices.map(d=>({...d,online:true}))}
  assert.deepEqual(reviseRestore(nowOnline,choose,previous,selected),{previous:'',chats:[]})
})
