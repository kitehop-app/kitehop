// Run with node --test src/feed.test.mjs from the web directory.
import assert from 'node:assert/strict'
import test from 'node:test'
import {setImmediate as drain} from 'node:timers/promises'
import * as api from './api.ts'
import {startFeed} from './feed.ts'

// The real NDJSON reader consumes synthetic responses. Advance a frame
// explicitly after pending stream reads to observe each published snapshot.
function fixture(t) {
  const frames = new Map()
  let ticket = 0
  globalThis.requestAnimationFrame = fn => { frames.set(++ticket, fn); return ticket }
  globalThis.cancelAnimationFrame = key => frames.delete(key)
  const events = [], messages = [], requests = []
  const state = {id:'before', items:undefined, current:undefined, errors:[]}
  t.mock.method(globalThis, 'fetch', (url, {signal,method}) => {
    assert.equal(method,'GET')
    if (url === '/api/status') {
      requests.push(signal)
      if (state.slow) {
        const next = state.slow
        state.slow = null
        return next.promise
      }
      return Response.json({id:state.id, grouped:true,preferences:state.preferences})
    }
    assert.ok(url === '/api/events' || url === '/api/messages?follow=true')
    const streams = url === '/api/events' ? events : messages
    return new Response(new ReadableStream({
      start(c) {
        streams.push({
          signal,
          push: row => c.enqueue(new TextEncoder().encode(JSON.stringify(row)+'\n')),
          end: () => c.close(),
        })
      },
    }))
  })
  const stop = startFeed(false, api, {
    history: (_,items) => { state.items = items?.map(m=>m.id) },
    status: s => { state.current = s?.id; state.displayed = s?.preferences },
    error: e => state.errors.push(e),
  })
  t.after(() => {
    stop()
    delete globalThis.requestAnimationFrame
    delete globalThis.cancelAnimationFrame
  })
  async function paint() {
    await drain()
    for (const fn of frames.values()) fn()
    frames.clear()
  }
  return {events,messages,requests,state,paint,stop}
}

const ready = {type:'ready'}
const message = id => ({type:'message',message:{id,time_ms:1}})

test('a preference event updates another window without restarting history',async t=>{
  const {events,messages,state,paint} = fixture(t)
  state.preferences = {language:'system',preview:'source'}
  events[0].push(ready)
  await paint()
  messages[0].push(message('retained'))
  messages[0].push(ready)
  await paint()
  assert.deepEqual(state.displayed,state.preferences)
  const snapshot = state.items
  state.preferences = {language:'zh',preview:'private'}
  events[0].push({type:'preferences'})
  await paint()
  assert.deepEqual(state.displayed,state.preferences)
  assert.equal(state.items,snapshot)
  assert.equal(messages.length,1)
  assert.equal(events.length,1)
  assert.ok(!messages[0].signal.aborted)
  messages[0].push(message('sent'))
  await paint()
  assert.deepEqual(state.items,['retained','sent'])
})

test('preference changes post only the selected field and check the response',async t=>{
  const signal = new AbortController().signal
  const calls=[]
  t.mock.method(globalThis,'fetch',(url,init)=>{
    assert.equal(url,'/api/preferences')
    assert.equal(init.method,'POST')
    assert.equal(init.signal,signal)
    calls.push(JSON.parse(init.body))
    if (calls.length===4) return Response.json({error:'storage'},{status:500})
    return Response.json({language:'en',preview:'private'})
  })
  await api.setPreference('language','en',signal)
  await api.setPreference('preview','private',signal)
  await assert.rejects(api.setPreference('preview','full',signal),/service/)
  await assert.rejects(api.setPreference('language','zh',signal),/storage/)
  assert.deepEqual(calls,[{language:'en'},{preview:'private'},{preview:'full'},{language:'zh'}])
})

test('a missing settings response cannot confirm a privacy change',async t=>{
  t.mock.method(globalThis,'fetch',()=>Response.json(null))
  await assert.rejects(api.setPreference('preview','private',new AbortController().signal),/service/)
})

test('a deletion cannot publish a partial snapshot or be undone by a late row', async t => {
  const {events,messages,state,paint} = fixture(t)
  events[0].push(ready)
  await paint()
  messages[0].push(message('first'))
  events[0].push({type:'deleted',id:'first'})
  events[0].push({type:'deleted',id:'second'})
  await paint()
  assert.equal(state.items, undefined)
  messages[0].push(message('second'))
  messages[0].push(message('third'))
  messages[0].push(ready)
  await paint()
  assert.deepEqual(state.items,['third'])
})

for (const first of ['messages','events']) {
  test(first + ' ends first when the previous identity is retired', async t => {
    const {events,messages,requests,state,paint} = fixture(t)
    events[0].push(ready)
    await paint()
    messages[0].push(message('old'))
    messages[0].push(ready)
    await paint()
    assert.deepEqual(state.items,['old'])
    const check = state.slow = Promise.withResolvers()
    const [one,two] = first==='messages' ? [messages,events] : [events,messages]
    one[0].end()
    two[0].end()
    await paint()
    assert.equal(requests.length,2)
    assert.equal(state.current,undefined)
    assert.equal(state.items,undefined)
    assert.ok(two[0].signal.aborted)
    state.id = 'after'
    check.resolve(Response.json({id:'after',grouped:true}))
    await paint()
    assert.equal(events.length,2)
    events[1].push(ready)
    await paint()
    messages[1].push(message('fresh'))
    messages[1].push(ready)
    await paint()
    assert.deepEqual(state.errors,[])
    assert.equal(state.current,'after')
    assert.deepEqual(state.items,['fresh'])
  })
}

test('a retirement before ready can reconnect once but cannot loop',async t => {
  const {events,state,paint} = fixture(t)
  events[0].end()
  await paint()
  assert.equal(events.length,2)
  assert.deepEqual(state.errors,[])
  events[1].end()
  await paint()
  assert.equal(events.length,2)
  assert.equal(state.errors.length,1)
})

test('a first status from another identity cannot use the original subscription',async t => {
  const {events,messages,state,paint} = fixture(t)
  state.id = 'after'
  events[0].push({...ready,id:'before'})
  events[0].end()
  await paint()
  assert.equal(messages.length,0)
  assert.ok(events[0].signal.aborted)
  events[1].push({...ready,id:'after'})
  await paint()
  assert.equal(state.current,'after')
  assert.equal(messages.length,1)
  assert.deepEqual(state.errors,[])
})

test('an expired archive prompts an identity check, a pairing failure does not',async t => {
  t.mock.method(globalThis,'fetch',() => new Response('{"type":"error","error":"expired"}\n'))
  const signal = new AbortController().signal
  await assert.rejects(api.stream('archives',signal).next(), api.StreamEnded)
  await assert.rejects(api.stream('rejoin',signal).next(),
    error => error.message === 'expired' && !(error instanceof api.StreamEnded))
})

test('same identity EOF is checked once and does not retry',async t => {
  const {events,messages,requests,state,paint} = fixture(t)
  events[0].push(ready)
  await paint()
  messages[0].end()
  await paint()
  assert.equal(requests.length,2)
  assert.equal(events.length,1)
  assert.equal(state.errors.length,1)
})

test('a late check cannot reopen a closed view',async t => {
  const {events,messages,state,paint,stop} = fixture(t)
  events[0].push(ready)
  await paint()
  const check = state.slow = Promise.withResolvers()
  messages[0].end()
  await paint()
  stop()
  check.resolve(Response.json({id:'after',grouped:true}))
  await paint()
  assert.equal(events.length,1)
  assert.deepEqual(state.errors,[])
})

test('older status results cannot overwrite a replacement identity',async t => {
  const {events,messages,requests,state,paint} = fixture(t)
  events[0].push(ready)
  await paint()
  const stale = state.slow = Promise.withResolvers()
  events[0].push({type:'devices'})
  await paint()
  assert.equal(requests.length,2)
  state.id = 'after'
  messages[0].end()
  await paint()
  assert.ok(requests[1].aborted)
  assert.equal(events.length,2)
  events[1].push(ready)
  await paint()
  stale.resolve(Response.json({id:'before',grouped:true}))
  await paint()
  assert.equal(events.length,2)
  assert.equal(messages.length,2)
  assert.equal(state.current,'after')
  assert.deepEqual(state.errors,[])
})

test('file-only messages have the same searchable text as their preview', () => {
  assert.equal(api.content({file:'notes.txt'}), 'notes.txt')
  assert.equal(api.content({file:'notes.txt',text:''}), 'notes.txt')
  assert.equal(api.content({text:'hello'}), 'hello')
})

test('a new status delivered before EOF retires the previous streams',async t => {
  const {events,messages,state,paint} = fixture(t)
  events[0].push(ready)
  await paint()
  state.id = 'after'
  events[0].push({type:'refresh'})
  await paint()
  assert.ok(events[0].signal.aborted)
  assert.ok(messages[0].signal.aborted)
  assert.equal(state.current, undefined)
  events[1].push(ready)
  await paint()
  assert.equal(state.current,'after')
  assert.equal(events.length,2)
  assert.equal(messages.length,2)
  assert.deepEqual(state.errors,[])
})

test('a truncated line is never interpreted as a clean identity change',async t => {
  t.mock.method(globalThis, 'fetch', () => new Response('{"type":"ready"'))
  await assert.rejects(api.stream('events', new AbortController().signal).next(),
    error => error.message === 'service' && !(error instanceof api.StreamEnded))
})
