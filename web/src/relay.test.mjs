import test from 'node:test'
import assert from 'node:assert/strict'
import {pack,packText,packImage,contents,textFits,fromPaste,readClipboard,writeClipboard} from './clipboard.ts'

test('only an explicit read accesses the clipboard, and a write is separate',async t=>{
  const calls=[]
  const old=Object.getOwnPropertyDescriptor(navigator,'clipboard')
  Object.defineProperty(navigator,'clipboard',{configurable:true,value:{
    readText:async()=>{calls.push('read');return '早上好🪁\n'},
    writeText:async value=>calls.push(value),
  }})
  t.after(()=>{if(old)Object.defineProperty(navigator,'clipboard',old);else delete navigator.clipboard})
  const text=await contents(await readClipboard())
  assert.deepEqual(calls,['read'])
  await writeClipboard(text)
  assert.deepEqual(calls,['read','早上好🪁\n'])
})
test('transfer limits are measured in bytes',async()=>{
  assert.equal(textFits('x'.repeat(1<<20)),true)
  assert.equal(textFits('文'.repeat(400000)),false)
  assert.equal(textFits(''),true)
  assert.throws(()=>packText('文'.repeat(400000)),/relay_large/)
  assert.throws(()=>packText(''),/relay_invalid/)
  assert.equal((await contents(packText('x'.repeat(1<<20)))).length,1<<20)
  await assert.rejects(packImage(new Blob(['x'],{type:'text/html'})),/relay_invalid/)
  await assert.rejects(contents(pack('text',Uint8Array.of(255))))
  assert.throws(()=>pack('png',new Uint8Array(4194305)),/relay_large/)
})

test('pasting snapshots the event without reading the system clipboard',async()=>{
  let text='来自另一台电脑'
  const staged=fromPaste({files:[],items:[],getData:kind=>kind==='text/plain'?text:''})
  text=''
  assert.equal(await contents(await staged),'来自另一台电脑')
  const file=new Blob([Uint8Array.of(1,2,3)],{type:'image/png'})
  const png={kind:'file',getAsFile:()=>file}
  const image=await fromPaste({files:[],items:[{kind:'file',getAsFile:()=>null},
    {kind:'file',getAsFile:()=>new Blob([],{type:'image/tiff'})},png]})
  await assert.rejects(fromPaste({files:[],items:[png,png]}),/relay_invalid/)
  await assert.rejects(fromPaste({files:[file,file]}),/relay_invalid/)
  assert.deepEqual(image,{kind:'png',data:'AQID'})
  await assert.rejects(fromPaste({files:[new Blob([],{type:'application/pdf'})]}),/relay_invalid/)
})

test('a late permission reply cannot read an abandoned clipboard item',async t=>{
  const old=Object.getOwnPropertyDescriptor(navigator,'clipboard')
  let resolve,accessed=false
  const pending=new Promise(done=>{resolve=done})
  Object.defineProperty(navigator,'clipboard',{configurable:true,value:{read:()=>pending}})
  t.after(()=>{if(old)Object.defineProperty(navigator,'clipboard',old);else delete navigator.clipboard})
  const ctl=new AbortController()
  const read=readClipboard(ctl.signal)
  ctl.abort()
  resolve([{types:['text/plain'],getType:async()=>{accessed=true;return new Blob(['late'])}}])
  await assert.rejects(read,{name:'AbortError'})
  assert.equal(accessed,false)
})

test('cancellation stops processing late text and image representations',async t=>{
  const old=Object.getOwnPropertyDescriptor(navigator,'clipboard')
  t.after(()=>{if(old)Object.defineProperty(navigator,'clipboard',old);else delete navigator.clipboard})
  for(const type of ['fallback','text/plain','image/png']){
    const ctl=new AbortController()
    let decoded=false
    const clipboard=type==='fallback'?{readText:async()=>{ctl.abort();return 'late'}}:{
      read:async()=>[{types:[type],getType:async()=>{
        ctl.abort()
        return {type,size:1,text:async()=>{decoded=true;return 'late'},arrayBuffer:async()=>{decoded=true;return new ArrayBuffer(1)}}
      }}],
    }
    Object.defineProperty(navigator,'clipboard',{configurable:true,value:clipboard})
    await assert.rejects(readClipboard(ctl.signal),{name:'AbortError'})
    assert.equal(decoded,false)
  }
})

test('multiple clipboard images are rejected before loading any content',async t=>{
  const old=Object.getOwnPropertyDescriptor(navigator,'clipboard')
  const item={types:['image/png'],getType:async()=>assert.fail('ambiguous image read')}
  Object.defineProperty(navigator,'clipboard',{configurable:true,value:{read:async()=>[item,item]}})
  t.after(()=>{if(old)Object.defineProperty(navigator,'clipboard',old);else delete navigator.clipboard})
  await assert.rejects(readClipboard(),/relay_invalid/)
})
