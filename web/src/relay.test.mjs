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
  const image=await fromPaste({files:[],items:[{kind:'file',getAsFile:()=>file}]})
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
