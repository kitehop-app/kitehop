import test from 'node:test'
import assert from 'node:assert/strict'
import {appLock} from './api.ts'

test('the native app lock is read without changing it and writes only the requested switch value',async t=>{
  const owner=new AbortController()
  const calls=[]
  t.mock.method(globalThis,'fetch',async(path,options)=>{
    assert.equal(path,'/api/app-lock')
    assert.equal(options.signal,owner.signal)
    assert.equal(options.cache,'no-store')
    assert.equal(options.redirect,'error')
    calls.push([options.method,options.body])
    return Response.json({enabled:options.method==='GET'||JSON.parse(options.body).enabled})
  })
  assert.equal(await appLock(owner.signal),true)
  assert.equal(await appLock(owner.signal,false),false)
  assert.equal(await appLock(owner.signal,true),true)
  assert.deepEqual(calls,[['GET',undefined],['POST','{"enabled":false}'],['POST','{"enabled":true}']])
})

test('a cancelled, refused or inconsistent native reply never confirms a change',async t=>{
  let response
  t.mock.method(globalThis,'fetch',async()=>response)
  const signal=new AbortController().signal
  for(const data of [null,{}, {enabled:0}, {enabled:true,error:'failure'}, {enabled:false}]){
    response=Response.json(data)
    await assert.rejects(appLock(signal,true),/service/)
  }
  for(const code of ['lock_cancelled','lock_busy','lock_unavailable','lock_storage']){
    response=Response.json({error:code},{status:409})
    await assert.rejects(appLock(signal,false),{message:code})
  }
  response=Response.json({error:'not_found'},{status:404})
  await assert.rejects(appLock(signal),/not_found/)
})
