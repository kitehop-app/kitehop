import test from 'node:test'
import assert from 'node:assert/strict'
import {isCaptureKey,captureTrigger,shortcutLabel,readyForShortcuts} from './shortcut.ts'

test('only the platform screenshot chord outside composition is recognized',()=>{
  for(const mac of [true,false]){
    assert.equal(shortcutLabel(mac),mac?'⌘⇧X':'Ctrl+Shift+X')
    const e={isTrusted:true,key:'X',code:'KeyX',shiftKey:true,ctrlKey:!mac,metaKey:mac}
    assert.ok(isCaptureKey(e,mac))
    assert.ok(isCaptureKey({...e,key:'ч'},mac))
    assert.ok(!isCaptureKey(e,!mac))
    for(const delta of [{isTrusted:false},{isComposing:true},{keyCode:229},{defaultPrevented:true},
      {key:'v',code:'KeyV'},{key:'q'},{altKey:true},{shiftKey:false},{metaKey:true,ctrlKey:true}]){
      assert.ok(!isCaptureKey({...e,...delta},mac))
    }
  }
})

test('native wakeups and local keydowns fire once even if delivered out of order',t=>{
  let fired=0
  const trigger=captureTrigger(()=>fired++)
  t.mock.method(Date,'now',()=>10000)
  for(const item of [undefined,null,'9000',0,NaN,Infinity,10017,7000,8123.5])trigger(item)
  assert.equal(fired,0)
  trigger(8500)
  trigger(8500)
  trigger(8999)
  trigger(8400)
  assert.equal(fired,1)
  trigger(9000)
  trigger(8500)
  trigger(10002)
  assert.equal(fired,3)
})

test('a native window can deliver queued shortcuts after login',t=>{
  const messages=[]
  const ctl=new AbortController()
  globalThis.window={_wails:{invoke:m=>messages.push(m)}}
  t.after(()=>delete globalThis.window)
  readyForShortcuts(ctl.signal)
  globalThis.window={chrome:{webview:{postMessage:m=>messages.push(m)}}}
  readyForShortcuts(ctl.signal)
  readyForShortcuts(ctl.signal)
  ctl.abort()
  readyForShortcuts(ctl.signal)
  assert.deepEqual(messages,['wails:runtime:ready','wails:runtime:ready'])
})

test('a delayed core bridge is announced once even across chat changes',t=>{
  const messages=[]
  const ctl=new AbortController()
  globalThis.window=new EventTarget()
  globalThis.document={readyState:'loading'}
  t.after(()=>{delete globalThis.window;delete globalThis.document})
  window.chrome={webview:{}}
  readyForShortcuts(ctl.signal)
  window.chrome.webview.postMessage=m=>messages.push(m)
  window.dispatchEvent(new Event('load'))
  readyForShortcuts(ctl.signal)
  assert.deepEqual(messages,['wails:runtime:ready'])
})
