import assert from 'node:assert/strict'
import test from 'node:test'
import {fileURLToPath} from 'node:url'
import {createElement} from 'react'
import {renderToStaticMarkup} from 'react-dom/server'
import {runnerImport} from 'vite'
import {login,openWebLink,webPanel,webURL} from './api.ts'

const raw='https://example.org/search?q=C++%20%2b&lang=中文&x=a%2Fb&x=b#页'
const destination='https://example.org/search?q=C++%20%2b&lang=%E4%B8%AD%E6%96%87&x=a%2Fb&x=b#%E9%A1%B5'

test('only complete HTTP(S) URLs with a valid authority become destinations',()=>{
  assert.equal(webURL(raw),destination)
  assert.equal(webURL('HTTP://[::1]:8080/a?b=1#here'),'http://[::1]:8080/a?b=1#here')
  assert.equal(webURL('https://例.org/δ'),'https://xn--fsq.org/%CE%B4')
  const prefix='https://example.org/'
  assert.equal(webURL(prefix+'a'.repeat(16384-prefix.length)).length,16384)
  for(const input of ['file:///a','mailto:name@example.org','data:text/plain,a','javascript:alert(1)','//example.org',
    'https:/example.org','https:///example.org','http://','http://:80','https://example.org:', 'http://example.org:65536','http://example.org:0',
    'https://user:pw@example.org','https://@example.org','https://%65xample.org','https://example.org\\x',
    prefix+'a b',prefix+'a\nb',prefix+'a\u0000b',prefix+'a\u202eb',prefix+'"x"',prefix+'a%2',prefix+'中'.repeat(2000)]){
    assert.equal(webURL(input),undefined,input)
  }
})

test('render selectable, focusable destinations without creating navigable or loadable elements',async t=>{
  const path=fileURLToPath(new URL('./MessageBody.tsx',import.meta.url))
  const {module:{default:Formatted}}=await runnerImport(path)
  const fetch=t.mock.method(globalThis,'fetch',()=>assert.fail('render requested a page'))
  const render=text=>renderToStaticMarkup(createElement(Formatted,{text,openLink:()=>assert.fail('render opened a link')}))
  const html=render(raw+'\n[https://label.test]('+raw+')\n<http://example.org:8080/>')
  assert.equal(html.match(/role="link"/g)?.length,3)
  assert.equal(html.match(/tabindex="0"/g)?.length,3)
  assert.doesNotMatch(html,/<a\b|<img\b|<iframe\b| href=/)
  const visible=html.replace(/<[^>]*>/g,'').replaceAll('&amp;','&')
  assert.ok(visible.includes(raw))
  assert.ok(visible.includes('https://label.test ('+destination+')'))
  const urls=text=>Array.from(render(text).matchAll(/title="([^"]+)"/g),m=>m[1].replaceAll('&amp;','&'))
  assert.deepEqual(urls('www.example.org http://www.example.org'),['https://www.example.org/','http://www.example.org/'])
  for(const end of ['。','。”','？','！','，','’','）','】','》','.”']){
    const text='请看 '+raw+end
    assert.deepEqual(urls(text),[destination])
    assert.ok(render(text).includes('</span>'+end))
  }
  const exact='https://example.org/a%E3%80%82'
  assert.deepEqual(urls('[title](https://example.org/a。) <https://example.org/a。> '+exact),[exact,exact,exact])
  assert.deepEqual(urls('参考 (https://example.org/a)。 (https://example.org/a_(b))。 [https://example.org/x]，'),
    ['https://example.org/a','https://example.org/a_(b)','https://example.org/x'])
  assert.deepEqual(urls('Inline <span data-src=https://example.org/>https://inside.test/</span> https://after.test/'),
    ['https://after.test/'])
  const paired='https://example.org/a（b）'
  assert.deepEqual(urls('请看（'+paired+'） <'+paired+'）>'),[webURL(paired),webURL(paired+'）')])
  for(const fragment of ['**a <code>b** https://example.org/</code>','**<a href="https://a.test">x** <https://b.test></a>',
    '<code>a **b</code> c**','Inline <span><b>x</b> https://example.org/</span>','<a>https://example.org/</a>',
    '<code>[x </code>](https://a.test)','<span>![x </span>](https://a.test)',
    '[a <code>b](https://a.test) https://inside.test/</code>','[a <code>b](javascript:1) https://inside.test/</code>',
    '![a <code>b](https://a.test) https://inside.test/</code>',
    'Inline <img src="https://example.org"> <br>']){
    assert.deepEqual(urls(fragment+' https://after.test/'),['https://after.test/'],fragment)
  }
  for(const prefix of ['Use Array<T>','Press <Enter>','Pass <token>']){
    const text=prefix+' and read **docs** https://after.test/'
    assert.match(render(text),/<strong>docs<\/strong>/)
    assert.deepEqual(urls(text),['https://after.test/'])
  }
  const list='- Pass <token>\n  - https://after.test/ </token>'
  assert.equal(render(list).match(/<ul>/g)?.length,2)
  assert.deepEqual(urls(list),['https://after.test/'])
  for(const text of ['Use <span>\n\nhttps://after.test/ </span>', '| A | B |\n|---|---|\n| <span> | https://after.test/ </span> |']){
    assert.deepEqual(urls(text),['https://after.test/'])
  }
  for(const text of ['<img src="https://example.org">','<a href="https://example.org">go</a>',
    'Inline <code>https://example.org/</code>', '![alt](https://example.org/img)',
    '[![alt](https://example.org/img)](https://example.org/)','[<https://example.org>](https://other.test)',
    '[bad](javascript:alert(1))','[bad](https://@example.org)','https://user:pw@example.org/',
    '~~~\n'+raw+'\n~~~','`'+raw+'`']){
    assert.doesNotMatch(render(text),/role="link"|<a\b|<img\b|<iframe\b/,text)
  }
  assert.equal(fetch.mock.callCount(),0)
})

test('the window capability survives refresh and never falls back to a browser on failure',async t=>{
  const signal=new AbortController().signal
  const storage=new Map(),tabs=[],posts=[],panels=[]
  const globals={
    location:{hash:'#token=fixture',pathname:'/'},
    history:{replaceState(){location.hash=''}},
    document:{documentElement:{classList:{toggle(){}}}},
    sessionStorage:{getItem:k=>storage.get(k),setItem:(k,v)=>storage.set(k,v)},
    window:{open:(...args)=>tabs.push(args)},
  }
  for(const [key,value] of Object.entries(globals)){
    const original=Object.getOwnPropertyDescriptor(globalThis,key)
    Object.defineProperty(globalThis,key,{configurable:true,value})
    t.after(()=>original?Object.defineProperty(globalThis,key,original):delete globalThis[key])
  }
  let webLinks=true,reply={ok:true},status=200,sessions=0
  t.mock.method(globalThis,'fetch',async(path,options)=>{
    if(path==='/session'){
      sessions++
      return Response.json({key:'fixture-key',webLinks,webPanel:webLinks})
    }
    assert.equal(options.method,'POST')
    assert.equal(options.headers['X-KiteHop'],'fixture-key')
    assert.equal(options.credentials,'same-origin')
    assert.equal(options.redirect,'error')
    assert.equal(options.cache,'no-store')
    assert.equal(options.signal,signal)
    if(path==='/api/web-panel'){
      const body=JSON.parse(options.body)
      assert.equal(options.keepalive,!body.pages.length)
      panels.push(body)
      return Response.json({url:body.url,loading:false,back:false,forward:false,close:false})
    }
    assert.equal(path,'/api/open-link')
    posts.push(JSON.parse(options.body))
    return Response.json(reply,{status})
  })
  await login(signal)
  assert.equal(storage.get('kitehop.webLinks'),'1')
  const id='a'.repeat(32)
  const panel={pages:[id],active:id,url:destination,bounds:[.2,.1,.8,.9],action:''}
  const retired={pages:[],active:'',url:'',bounds:[0,0,0,0],action:''}
  await webPanel(panel,signal)
  await openWebLink(raw,signal)
  const reload=await import('./api.ts?reload')
  await reload.login(signal)
  await reload.webPanel(retired,signal)
  assert.deepEqual(panels,[{...panel,seq:1},{...retired,seq:2}])
  await reload.openWebLink(raw,signal)
  assert.equal(sessions,1)
  assert.deepEqual(posts,[{url:destination},{url:destination}])
  for(reply of [null,{},{ok:1},{ok:false},{ok:true,error:'failed'}]){
    await assert.rejects(openWebLink(raw,signal),/service/)
  }
  status=503
  reply={error:'open_link'}
  await assert.rejects(openWebLink(raw,signal),/open_link/)
  assert.deepEqual(tabs,[])
  const count=posts.length
  storage.delete('kitehop.webLinks')
  await assert.rejects(reload.openWebLink(raw,signal),/service/)
  webLinks=undefined
  location.hash='#token=missing'
  await login(signal)
  await assert.rejects(openWebLink(raw,signal),/service/)
  webLinks=false
  location.hash='#token=other'
  await login(signal)
  assert.equal(storage.get('kitehop.webLinks'),'0')
  await assert.rejects(openWebLink('javascript:void(0)',signal),/input/)
  await assert.rejects(openWebLink(raw,AbortSignal.abort()),/input/)
  const tab=await import('./api.ts?browser-reload')
  await tab.login(signal)
  await assert.rejects(tab.webPanel(panel,signal),/service/)
  assert.equal(panels.length,2)
  await tab.openWebLink(raw,signal)
  assert.equal(sessions,3)
  assert.deepEqual(tabs,[[destination,'_blank','noopener,noreferrer']])
  assert.equal(posts.length,count)
})
