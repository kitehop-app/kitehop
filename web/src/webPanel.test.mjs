import assert from 'node:assert/strict'
import test from 'node:test'
import {setImmediate as drain} from 'node:timers/promises'
import {fileURLToPath} from 'node:url'
import {createElement} from 'react'
import {renderToStaticMarkup} from 'react-dom/server'
import {runnerImport} from 'vite'
import {addPage,closePage,openWebPage,retainedPages,webPageID} from './formats.ts'
import {hiddenPanel,panelBounds,panelSync,watchCovers} from './webPanel.ts'

const id='a'.repeat(32),other='b'.repeat(32)
const url='https://example.org/search?q=a+b&lang=%E4%B8%AD#details'
const view={pages:[id,other],active:id,url,bounds:[.4,.1,.6,.9],action:''}
const status={url,back:false,forward:false,loading:false,close:false}

test('web tabs and files share ordering, but not identities, limits or view state',()=>{
  const files=addPage([],{id:'caption',device:'d',name:'guide.pdf',size:12})
  files[0].mark.page=4
  const open=(pages,source='caption',address=url)=>openWebPage(pages,'d',false,source,address,webPageID())
  const first=open(files)
  assert.match(first.active,/^[a-f0-9]{32}$/)
  assert.equal(first.pages[1].message,'caption')
  assert.equal(first.pages[1].name,'example.org')
  assert.equal(open(first.pages).active,first.active)
  const second=open(first.pages,'second')
  assert.notEqual(second.active,first.active)
  assert.equal(closePage(second.pages,second.active,second.active).active,first.active)
  const third=open(second.pages,'caption',url+'2')
  assert.equal(third.pages.length,4)
  let {pages}=third
  for(let i=0;i<5;i++)pages=open(pages,'extra'+i).pages
  assert.equal(open(pages,'one-too-many'),undefined)
  assert.equal(open(pages).active,first.active)
  assert.equal(pages[0].mark.page,4)
  const items=pages.map(p=>({id:p.message||p.id}))
  for(const [device,archive,remaining] of [['d',true,items],['d',false,[]],['new',false,items],['',false,items]]){
    const retired=retainedPages(pages,device,archive,remaining,()=>false)
    assert.equal(retired.length,0)
    assert.equal(open(retired,'new-source').pages.length,1)
    assert.deepEqual(retainedPages(retired,'d',false,items,()=>true),[])
  }
})

test('tabs navigating to the same host get short ordinal labels for both tab and close button',async()=>{
  const {module:{TabBar}}=await runnerImport(fileURLToPath(new URL('./viewer.tsx',import.meta.url)))
  const pages=[{id,url},{id:other,url:'https://other.test/'}]
  const webStates={[id]:{url:'https://site.test/a'},[other]:{url:'https://site.test/b'}}
  const html=renderToStaticMarkup(createElement(TabBar,{tabs:{pages,active:pages[0]},split:true,webStates}))
  for(const n of [1,2]){
    assert.ok(html.includes('site.test</bdi><small>'+n+'</small>'))
    assert.ok(html.includes('aria-label="Close site.test '+n+'"'))
  }
})

test('panel bounds are confined to the viewport below the toolbar',()=>{
  assert.deepEqual(panelBounds({left:399.5,top:99.5,right:1001,bottom:1001},1000,1000),view.bounds)
  for(const top of [0,1000,1500])assert.equal(panelBounds({left:0,right:900,top,bottom:1000},900,1000),undefined)
  assert.equal(panelBounds({left:500,right:500,top:44,bottom:900},900,900),undefined)
  assert.deepEqual(hiddenPanel([]),{pages:[],active:'',url:'',bounds:[0,0,0,0],action:''})
})

function fixture(t){
  t.mock.timers.enable({apis:['setTimeout']})
  const calls=[],updates=[]
  const sync=panelSync((input,signal)=>{
    const {promise,resolve,reject}=Promise.withResolvers()
    calls.push({input,signal,resolve,reject})
    return promise
  },reply=>updates.push(reply))
  t.after(sync.cancel)
  return {calls,updates,sync,tick:ms=>t.mock.timers.tick(ms)}
}

test('class-only covers hide and restore the view without remeasuring unrelated changes',t=>{
  let changed,classes='',queries=0
  const target={closest:()=>null,getAttribute:()=>classes}
  globalThis.document={body:{},querySelector(selector){
    queries++
    return selector.split(',').includes('.'+classes)?target:null
  }}
  globalThis.MutationObserver=class{
    constructor(callback){changed=callback}
    observe(body,options){
      assert.equal(body,document.body)
      assert.ok(options.attributeFilter.includes('class')&&options.attributeOldValue)
    }
    disconnect(){}
  }
  t.after(()=>{delete globalThis.document;delete globalThis.MutationObserver})
  const {calls,sync}=fixture(t)
  const cover=watchCovers(target,()=>sync.update(cover.covered?hiddenPanel(view.pages):view))
  const change=next=>{
    const oldValue=classes
    classes=next
    changed([{target,attributeName:'class',oldValue}])
  }
  change('grouped')
  change('mine')
  assert.equal(queries,1)
  for(const name of ['drawer-open','drop-file','toast','scrim','kh-shot']){
    change(name)
    assert.deepEqual(calls.at(-1).input,hiddenPanel(view.pages))
    change('')
    assert.deepEqual(calls.at(-1).input,view)
  }
  cover.disconnect()
})

test('failed hides retry only until acknowledged, superseded or out of attempts',async t=>{
  const {calls,sync,tick}=fixture(t)
  const hide=hiddenPanel([id])
  sync.update(hide)
  calls[0].resolve({...status,error:'unavailable'})
  await drain()
  tick(120)
  assert.deepEqual(calls[1].input,hide)
  calls[1].reject(Error('service'))
  await drain()
  sync.update(view)
  tick(400)
  assert.equal(calls.length,3)
  assert.equal(calls[2].input,view)
  sync.update(hiddenPanel([]))
  for(const delay of [120,400,1000,5000]){
    calls.at(-1).reject(Error('service'))
    await drain()
    tick(delay)
  }
  assert.equal(calls.length,7)
  sync.update(hide)
  calls.at(-1).reject(Error('lock_unavailable'))
  await drain()
  tick(10000)
  assert.equal(calls.length,8)
  sync.update(hiddenPanel([]))
  calls.at(-1).reject(Error('service'))
  await drain()
  tick(120)
  calls.at(-1).resolve(status)
  await drain()
  tick(10000)
  assert.equal(calls.length,10)
})

test('a cover, tab change or close supersedes pending reads and stops hidden polling',async t=>{
  const {calls,updates,sync,tick}=fixture(t)
  sync.update(view)
  sync.update({...view})
  assert.equal(calls.length,1)
  sync.update({...view,pages:[id]})
  assert.equal(calls[0].signal.aborted,true)
  calls[0].resolve({...status,close:true})
  sync.update(hiddenPanel([id]))
  calls[1].resolve(status)
  calls[2].resolve(status)
  await drain()
  tick(20000)
  assert.equal(calls.length,3)
  assert.deepEqual(updates,[])
  sync.update(view)
  sync.update({...view,active:other,url:url+'2'})
  calls[3].resolve({...status,error:'failed'})
  calls[4].resolve({...status,close:true})
  await drain()
  assert.deepEqual(updates,[{...status,close:true}])
  sync.update(hiddenPanel([]))
  assert.deepEqual(calls.at(-1).input,hiddenPanel([]))
})

test('navigation is sent once, late actions are ignored, and a lock resumes without replay',async t=>{
  const {calls,updates,sync,tick}=fixture(t)
  sync.update({...view,action:'back'})
  sync.update({...view,action:'reload'})
  calls[0].reject(Error('stale'))
  calls[1].resolve({...status,loading:true})
  await drain()
  tick(300)
  assert.deepEqual(calls[2].input,view)
  sync.update({...view,action:'stop'})
  calls[3].reject(Error('lock_unavailable'))
  await drain()
  tick(1500)
  assert.deepEqual(calls[4].input,view)
  calls[4].resolve(status)
  await drain()
  tick(900)
  assert.deepEqual(calls[5].input,view)
  assert.deepEqual(updates,[{...status,loading:true},status])
  sync.cancel()
  calls[5].resolve({...status,close:true})
  await drain()
  tick(2000)
  assert.equal(calls.length,6)
  assert.equal(updates.length,2)
})

test('an unavailable native panel is hidden and not automatically reopened',async t=>{
  const {calls,updates,sync,tick}=fixture(t)
  sync.update(view)
  const unavailable={...status,error:'unavailable'}
  calls[0].resolve(unavailable)
  await drain()
  assert.deepEqual(updates,[unavailable])
  assert.deepEqual(calls[1].input,hiddenPanel(view.pages))
  calls[1].resolve(status)
  await drain()
  tick(10000)
  assert.equal(calls.length,2)
})

test('a failed native request hides its content and permits explicit retry',async t=>{
  const {calls,updates,sync,tick}=fixture(t)
  sync.update(view)
  calls[0].reject(Error('service'))
  await drain()
  assert.deepEqual(calls[1].input,hiddenPanel(view.pages))
  assert.equal(updates[0].error,'unavailable')
  calls[1].resolve(status)
  await drain()
  tick(9000)
  assert.equal(calls.length,2)
  sync.update({...view,action:'reload'})
  calls[2].resolve(status)
  await drain()
  assert.equal(updates[1],status)
})

test('fallback and failed previews present a destination and explicit controls without embedding a site',async()=>{
  const {module:{WebViewer}}=await runnerImport(fileURLToPath(new URL('./WebViewer.tsx',import.meta.url)))
  const page={url,id}
  const render=(native,state)=>renderToStaticMarkup(createElement(WebViewer,{page,panel:{native,states:{[id]:state}}}))
  const fallback=render(false)
  assert.match(fallback,/Open this page in your browser/)
  assert.match(fallback,/example\.org\/search/)
  assert.doesNotMatch(fallback,/<iframe|<a\b| src=| href=/)
  const failed=render(true,{...status,url:'https://other.test/',error:'failed'})
  assert.match(failed,/Try again/)
  assert.match(failed,/title="https:\/\/other\.test\/"/)
  assert.match(failed,/Open in browser/)
})
