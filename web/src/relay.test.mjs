import test from 'node:test'
import assert from 'node:assert/strict'
import {pack,packText,packImage,contents,readClipboard,writeClipboard} from './clipboard.ts'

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
  assert.throws(()=>packText('文'.repeat(400000)),/relay_large/)
  assert.throws(()=>packText(''),/relay_invalid/)
  assert.equal((await contents(packText('x'.repeat(1<<20)))).length,1<<20)
  await assert.rejects(packImage(new Blob(['x'],{type:'text/html'})),/relay_invalid/)
  await assert.rejects(contents(pack('text',Uint8Array.of(255))))
  assert.throws(()=>pack('png',new Uint8Array(4194305)),/relay_large/)
})
