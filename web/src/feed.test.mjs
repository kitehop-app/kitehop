// Run with node --test src/feed.test.mjs from the web directory.
import assert from 'node:assert/strict'
import test from 'node:test'
import {setImmediate as drain} from 'node:timers/promises'
import * as api from './api.ts'
import {startFeed} from './feed.ts'

// The real NDJSON reader consumes synthetic responses. Advance a frame
// explicitly after pending stream reads to observe each published snapshot.
function fixture(t,archive=false) {
  const frames = new Map()
  let ticket = 0
  globalThis.requestAnimationFrame = fn => { frames.set(++ticket, fn); return ticket }
  globalThis.cancelAnimationFrame = key => frames.delete(key)
  const events = [], messages = [], requests = [], files = []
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
      return Response.json({id:state.id, grouped:state.grouped??true,preferences:state.preferences,attachments:state.attachments,removed:state.removed})
    }
    if (url === '/api/files') {
      files.push(signal)
      if (state.pending) {
        const next = state.pending
        state.pending = null
        return next.promise
      }
      return Response.json({device:state.id, files:[{id:'example',saved:state.saved || 0}]})
    }
    assert.ok(url === '/api/events' || url === (archive ? '/api/archives' : '/api/messages?follow=true'))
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
  const stop = startFeed(archive, api, {
    history: (_,items) => { state.items = items?.map(m=>m.id) },
    stalled: waiting => { state.stalled = waiting },
    onResume: (resume,signal) => { state.resume = resume; state.wakeSignal = signal },
    status: s => { state.current = s?.id; state.displayed = s?.preferences },
    files: report => { state.report=report },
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
  return {events,messages,requests,files,state,paint,stop,frames}
}

const ready = {type:'ready'}
const message = id => ({type:'message',message:{id,time_ms:1}})

for (const archive of [false,true]) {
  test((archive?'archive':'chat')+' publishes a complete snapshot without a frame',async t=>{
    const {events,messages,state,frames}=fixture(t,archive)
    events[0].push(ready)
    await drain()
    messages[0].push(message('one'))
    await drain()
    assert.equal(state.items,undefined)
    messages[0].push(archive?{type:'done'}:ready)
    await drain()
    assert.deepEqual(state.items,['one'])
    assert.equal(frames.size,0)
  })
}

test('only a stalled snapshot reconnects on resume, once until ready', async t=>{
  t.mock.timers.enable({apis:['setTimeout','Date']})
  const {events,messages,state,stop}=fixture(t)
  const tick=ms=>t.mock.timers.tick(ms)
  events[0].push(ready)
  await drain()
  const original=state.resume, signal=state.wakeSignal
  // Long histories are still making progress even after five seconds.
  for(let i=0;i<3;i++){
    tick(4000)
    messages[0].push(message('part'+i))
    await drain()
    original()
  }
  assert.equal(state.stalled,false)
  assert.equal(events.length,1)
  assert.equal(state.items,undefined)
  tick(5000)
  assert(state.stalled)
  original()
  assert(signal.aborted && messages[0].signal.aborted)
  assert.equal(state.stalled,false)
  events[1].push(ready)
  await drain()
  messages[0].push(ready)
  await drain()
  assert.equal(state.items,undefined)
  tick(5000)
  original()
  state.resume()
  assert.equal(events.length,2)
  assert(state.stalled)
  messages[1].push(message('fresh'))
  await drain()
  assert.equal(state.stalled,false)
  messages[1].push(ready)
  await drain()
  tick(60000)
  state.resume()
  assert.deepEqual(state.items,['fresh'])
  assert.equal(events.length,2)
  assert.equal(state.stalled,false)
  stop()
  assert(state.wakeSignal.aborted)
})

test('refresh cancels a queued update and resumes even when timers were suspended',async t=>{
  t.mock.timers.enable({apis:['Date','setTimeout'],now:1000})
  const {events,messages,frames,state,paint}=fixture(t)
  events[0].push(ready)
  await drain()
  messages[0].push(ready)
  messages[0].push(message('queued'))
  await drain()
  assert.equal(frames.size,1)
  events[0].push({type:'refresh'})
  await drain()
  assert.equal(frames.size,0)
  assert(messages[0].signal.aborted)
  messages[1].push(message('partial'))
  await paint()
  assert.equal(state.items,undefined)
  t.mock.timers.setTime(8000)
  state.id='after'
  state.resume()
  assert(messages[1].signal.aborted)
  assert.equal(state.current,undefined)
  events[1].push({...ready,id:'after'})
  await drain()
  messages[2].push(message('replacement'))
  messages[2].push(ready)
  await drain()
  assert.deepEqual(state.items,['replacement'])
  assert.equal(state.current,'after')
  assert.deepEqual(state.errors,[])
})

test('first status starts a fresh wait, but repeated refreshes cannot mask a stalled read',async t=>{
  t.mock.timers.enable({apis:['Date','setTimeout'],now:1000})
  const {events,messages,state}=fixture(t)
  t.mock.timers.tick(5000)
  assert(state.stalled)
  events[0].push({...ready,id:'before'})
  await drain()
  assert.equal(state.stalled,false)
  state.resume()
  assert.equal(events.length,1)
  t.mock.timers.tick(4000)
  events[0].push({type:'refresh'})
  await drain()
  assert(messages[0].signal.aborted)
  t.mock.timers.tick(1000)
  assert(state.stalled)
  state.resume()
  assert.equal(events.length,2)
  events[1].push({...ready,id:'before'})
  await drain()
  assert.equal(state.stalled,false)
  // The second sleep suspends timers. On wake, only manual retry is available.
  t.mock.timers.setTime(20000)
  state.resume()
  assert.equal(events.length,2)
  assert(state.stalled)
  messages.at(-1).end()
  await drain()
  assert.equal(state.errors.length,1)
  assert.equal(state.stalled,false)
})

test('failure and teardown cancel the loading timer and resume handler', async t=>{
  t.mock.timers.enable({apis:['setTimeout','Date']})
  const {events,messages,state,stop}=fixture(t)
  events[0].push(ready)
  await drain()
  messages[0].end()
  await drain()
  assert.equal(state.errors.length,1)
  assert(state.wakeSignal.aborted)
  t.mock.timers.tick(12000)
  state.resume()
  assert.equal(events.length,1)
  assert.equal(state.stalled,false)
  stop()
})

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

test('file progress is coalesced independently of history and refreshes after the last change',async t=>{
  t.mock.timers.enable({apis:['setTimeout']})
  const {events,messages,requests,files,state,paint} = fixture(t)
  state.attachments = true
  const slow = state.pending = Promise.withResolvers()
  events[0].push(ready)
  await paint()
  messages[0].push(message('retained'))
  messages[0].push(ready)
  await paint()
  const snapshot = state.items
  for (let i=0; i<30; i++) events[0].push({type:'files'})
  await paint()
  assert.equal(files.length,1)
  assert.equal(requests.length,1)
  state.saved = 8000
  slow.resolve(Response.json({device:state.id,files:[]}))
  await paint()
  t.mock.timers.tick(250)
  await paint()
  assert.equal(files.length,2)
  assert.equal(state.report.data.files.get('example').saved,8000)
  events[0].push({type:'devices'})
  await paint()
  t.mock.timers.tick(250)
  await paint()
  assert.equal(files.length,3)
  assert.equal(requests.length,2)
  assert.equal(state.items,snapshot)
  assert.equal(messages.length,1)
  events[0].push({type:'refresh'})
  await paint()
  t.mock.timers.tick(250)
  await paint()
  assert.equal(files.length,4)
  assert.equal(messages.length,2)
  assert.deepEqual(state.errors,[])
})

test('late file status from a retired identity cannot repopulate a new window',async t=>{
  const {events,messages,files,state,paint} = fixture(t)
  state.attachments = true
  const old = state.pending = Promise.withResolvers()
  events[0].push(ready)
  await paint()
  state.id = 'new'
  messages[0].end()
  await paint()
  assert.ok(files[0].aborted)
  events[1].push(ready)
  await paint()
  const current = state.report
  assert.equal(current.device,'new')
  old.resolve(Response.json({device:'before',files:[{id:'old'}]}))
  await paint()
  assert.equal(state.report,current)
  assert.equal(state.report.data.files.has('old'),false)
})

test('mismatched file status hides controls without taking down the text stream',async t=>{
  t.mock.timers.enable({apis:['setTimeout']})
  const {events,messages,files,state,paint} = fixture(t)
  state.attachments = true
  state.pending = {promise:Response.json({device:'other',files:[{id:'private'}]})}
  events[0].push(ready)
  await paint()
  messages[0].push(message('still here'))
  messages[0].push(ready)
  state.report.reload()
  t.mock.timers.tick(250)
  assert.equal(state.report.data,undefined)
  await paint()
  assert.equal(files.length,2)
  assert.equal(state.report.data.device,state.id)
  assert.deepEqual(state.items,['still here'])
  assert.deepEqual(state.errors,[])
})

for (const mode of ['archive','legacy','removed']) {
  test(mode+' history never requests file operations',async t=>{
    const {events,files,state,paint} = fixture(t, mode==='archive')
    state.attachments = mode !== 'legacy'
    state.removed = mode === 'removed'
    events[0].push(ready)
    events[0].push({type:'files'})
    await paint()
    assert.equal(files.length,0)
    assert.deepEqual(state.errors,[])
  })
}

test('file uploads send the original bytes and one leaf name bound to the current device',async t=>{
  const signal = new AbortController().signal
  const file = new File(['abc'],'../../data\\图片 #&+.jpg')
  const caption = '中'.repeat(682)+' !'
  let calls = 0
  t.mock.method(globalThis,'fetch',(url,init)=>{
    calls++
    const parsed = new URL(url,'http://localhost')
    assert.equal(parsed.pathname,'/api/files')
    assert.equal(parsed.searchParams.get('name'),'图片 #&+.jpg')
    assert.equal(parsed.searchParams.get('caption'),caption)
    assert.equal(parsed.searchParams.get('device'),'local')
    assert.equal(init.method,'POST')
    assert.equal(init.signal,signal)
    assert.equal(init.headers['Content-Type'],'application/octet-stream')
    assert.ok('X-KiteHop' in init.headers)
    assert.equal(init.redirect,'error')
    assert.equal(init.body,file)
    return Response.json({id:'sent'})
  })
  await api.upload('local',file,caption,signal)
  await assert.rejects(api.upload('local',file,caption+'!',signal),/caption/)
  await assert.rejects(api.upload('local',new File([],'..'),'',signal),/input/)
  assert.equal(calls,1)
  assert.equal(api.content({file:'shore.png',text:'Weekend'}),'shore.png\nWeekend')
})

test('save only hands a valid local ticket to the browser, never a canceled result',async t=>{
  const cancel = new AbortController()
  let reply = {}
  t.mock.method(globalThis,'fetch',(url,init)=>{
    assert.equal(url,'/api/files/item/export')
    assert.equal(init.signal,cancel.signal)
    assert.equal(init.method,'POST')
    assert.deepEqual(JSON.parse(init.body),{device:'local'})
    return Response.json(reply)
  })
  const save = () => api.fileAction('local','item','export',cancel.signal)
  assert.equal(await save(),undefined)
  for (const url of ['https://example.org','//example.org','/download/ticket','/api/download/../session','/api/download/a?b','/api/download/','javascript:alert(1)']) {
    reply={url}
    await assert.rejects(save(),/service/)
  }
  reply={url:'/api/download/ticket'}
  const late = save()
  cancel.abort()
  assert.equal(await late,undefined)
})

test('file metadata arriving before a history snapshot cannot strand a new attachment',async t=>{
  t.mock.timers.enable({apis:['setTimeout']})
  const {events,messages,files,state,paint}=fixture(t)
  state.attachments=true
  for (const [index,type] of ['ready','refresh'].entries()) {
    state.pending={promise:Response.json({device:state.id,files:index ? [] : null})}
    events[0].push({type})
    await paint()
    assert.equal(state.report.data.files.size,0)
    messages[index].push({type:'message',message:{id:'example',time_ms:1,file:'snapshot.txt'}})
    messages[index].push(ready)
    await paint()
    assert.ok(state.report.pending)
    assert.deepEqual(state.items,['example'])
    t.mock.timers.tick(250)
    await paint()
    assert.ok(state.report.data.files.has('example'))
    assert.equal(state.report.pending,false)
    assert.equal(files.length,2*(index+1))
    assert.equal(messages.length,index+1)
    t.mock.timers.tick(250)
  }
  assert.deepEqual(state.errors,[])
})

test('a deletion before the history row arrives updates storage usage',async t=>{
  t.mock.timers.enable({apis:['setTimeout']})
  const {events,messages,files,state,paint}=fixture(t)
  state.attachments=true
  events[0].push(ready)
  await paint()
  assert.ok(state.report.data.files.has('example'))
  events[0].push({type:'deleted',id:'example'})
  await paint()
  state.pending={promise:Response.json({device:state.id,usage:0,files:[]})}
  messages[0].push({type:'message',message:{id:'example',time_ms:1,file:'deleted.txt'}})
  messages[0].push(ready)
  await paint()
  t.mock.timers.tick(250)
  await paint()
  assert.deepEqual(state.items,[])
  assert.equal(state.report.data.files.size,0)
  assert.equal(state.report.data.usage,0)
  assert.equal(files.length,2)
})

test('a live attachment waits past an older file query and does not reload history',async t=>{
  t.mock.timers.enable({apis:['setTimeout']})
  const {events,messages,files,state,paint}=fixture(t)
  state.attachments=true
  const slow=state.pending=Promise.withResolvers()
  events[0].push(ready)
  await paint()
  messages[0].push(ready)
  messages[0].push({type:'message',message:{id:'example',time_ms:1,file:'new.txt'}})
  await paint()
  slow.resolve(Response.json({device:state.id,files:[]}))
  await paint()
  assert.ok(state.report.pending)
  t.mock.timers.tick(250)
  await paint()
  assert.equal(state.report.pending,false)
  assert.ok(state.report.data.files.has('example'))
  assert.deepEqual(state.items,['example'])
  assert.equal(files.length,2)
  assert.equal(messages.length,1)
})

test('duplicate holder names include a short ID even when one is this device',()=>{
  const a='a'.repeat(64),b='b'.repeat(64),c='c'.repeat(64)
  const labels=api.holderNames([{id:a,name:'Studio',current:true},{id:b,name:'Studio',current:true},
    {id:c,name:'Work',current:true},{id:'retired',name:'Work',current:false}])
  assert.equal(labels.get(a),'Studio · '+a.slice(0,12))
  assert.equal(labels.get(b),'Studio · '+b.slice(0,12))
  assert.equal(labels.get(c),'Work')
  assert.equal(labels.has('retired'),false)
  assert.equal(api.content({file:'old/path/\u202e',text:'OK'},'附件'),'附件\nOK')
})

test('a committed clear reports pending disk cleanup without repeating the action',async t=>{
  let calls=0
  t.mock.method(globalThis,'fetch',(url,init)=>{
    calls++
    assert.equal(url,'/api/files/item/clear')
    assert.deepEqual(JSON.parse(init.body),{device:'local'})
    return Response.json({cleanup:true})
  })
  assert.equal(await api.fileAction('local','item','clear',new AbortController().signal),'cleanup')
  assert.equal(calls,1)
})

test('an authenticated browser save creates and removes a download-only link',async t=>{
  const actions=[]
  const link={click(){actions.push('clicked')},remove(){actions.push('removed')}}
  globalThis.document={createElement:tag=>{assert.equal(tag,'a');return link},
    body:{append:el=>{assert.equal(el,link);actions.push('appended')}}}
  t.after(()=>{delete globalThis.document})
  t.mock.method(globalThis,'fetch',()=>Response.json({url:'/api/download/one-use'}))
  assert.equal(await api.fileAction('local','item','export',new AbortController().signal),'download')
  assert.equal(link.href,'/api/download/one-use')
  assert.equal(link.download,'')
  assert.equal(link.referrerPolicy,'no-referrer')
  assert.deepEqual(actions,['appended','clicked','removed'])
})

test('a completed invitation activates an already open empty chat',async t=>{
  const {events,messages,state,paint}=fixture(t)
  state.grouped=false
  events[0].push(ready)
  await paint()
  assert.deepEqual(state.items,[])
  assert.equal(messages.length,0)
  state.grouped=true
  events[0].push({type:'chats'})
  await paint()
  assert.equal(messages.length,1)
  messages[0].push(message('welcome'))
  messages[0].push(ready)
  await paint()
  assert.deepEqual(state.items,['welcome'])
  events[0].push({type:'chats'})
  await paint()
  assert.equal(messages.length,1)
  assert.deepEqual(state.items,['welcome'])
})
