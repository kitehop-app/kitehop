import {test} from 'node:test'
import assert from 'node:assert/strict'
import {prepareCapture} from './prepare.ts'
import {screenRequest} from '../api.ts'

function frames(t){
  let id=0
  const pending=new Map()
  globalThis.requestAnimationFrame=fn=>{pending.set(++id,fn);return id}
  globalThis.cancelAnimationFrame=n=>pending.delete(n)
  t.after(()=>{delete globalThis.requestAnimationFrame;delete globalThis.cancelAnimationFrame})
  return ()=>{
    const callbacks=[...pending.values()]
    pending.clear()
    for(const callback of callbacks)callback()
    return callbacks.length
  }
}

test('capture waits for both a clean paint and the editor module',async t=>{
  const paint=frames(t)
  let loaded
  const editor=new Promise(resolve=>{loaded=resolve})
  let started=false
  const ready=prepareCapture(editor,t.signal).then(value=>{started=true;return value})
  assert.equal(paint(),1)
  assert.equal(started,false)
  assert.equal(paint(),1)
  await Promise.resolve()
  assert.equal(started,false)
  loaded('editor')
  assert.equal(await ready,'editor')
  assert.equal(paint(),0)
})

test('cancel or editor failure retires the pending paint',async t=>{
  const paint=frames(t)
  const ctl=new AbortController()
  const ready=prepareCapture(Promise.resolve('editor'),ctl.signal)
  paint()
  ctl.abort()
  await assert.rejects(ready,{name:'AbortError'})
  assert.equal(paint(),0)
  await assert.rejects(prepareCapture(Promise.reject(Error('chunk failed')),t.signal),/chunk failed/)
  assert.equal(paint(),0)
})

test('a suspended WebView cannot start a late capture',async t=>{
  const paint=frames(t)
  t.mock.timers.enable({apis:['setTimeout']})
  const ready=prepareCapture(Promise.resolve('editor'),t.signal)
  t.mock.timers.tick(5000)
  await assert.rejects(ready,/capture_unavailable/)
  assert.equal(paint(),0)
})

test('including KiteHop only changes one request and never sends a preference',async t=>{
  const sends=[]
  t.mock.method(globalThis,'fetch',async(path,options)=>{
    sends.push([path,options.method,options.body])
    return new Response('{}')
  })
  for(const verb of ['','with-app',''])await screenRequest(verb,t.signal)
  assert.deepEqual(sends,[
    ['/api/capture','POST','{}'],
    ['/api/capture/with-app','POST','{}'],
    ['/api/capture','POST','{}'],
  ])
})
