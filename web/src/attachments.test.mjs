import test from 'node:test'
import assert from 'node:assert/strict'
import {sendAttachments} from './attachments.ts'

function draft() {
  return {text:'Notes',files:[
    new File(['a'],'same.txt'),
    new File([],'same.txt'),
    new File(['b'],'说明 # 1.txt'),
  ]}
}

test('uploads in order, waits for acknowledgement and captions only the first file',async ()=>{
  const original=draft()
  const controller=new AbortController()
  let active=false
  const seen=[],remaining=[]
  await sendAttachments('sender',original,controller.signal,async (device,file,caption,signal)=>{
    assert.equal(device,'sender')
    assert.equal(signal,controller.signal)
    assert.equal(active,false)
    active=true
    seen.push([await file.text(),caption])
    active=false
  },next=>remaining.push(next))
  assert.deepEqual(seen,[['a','Notes'],['',''],['b','']])
  assert.deepEqual(remaining.map(d=>[d.files.length,d.text]),[[2,''],[1,''],[0,'']])
  assert.equal(remaining[0].files[0],original.files[1])
})

test('a failed file and later files remain in the draft without duplicating prior sends',async ()=>{
  const original=draft()
  let queued=original
  const seen=[]
  const signal=new AbortController().signal
  await assert.rejects(sendAttachments('sender',queued,signal,async (_,file)=>{
    seen.push(file)
    if (file===original.files[1]) throw Error('file_space')
  },next=>queued=next),/file_space/)
  assert.equal(queued.text,'')
  assert.equal(queued.files[0],original.files[1])
  await sendAttachments('sender',queued,signal,async (_,file,caption)=>{
    assert.equal(caption,'')
    seen.push(file)
  },next=>queued=next)
  assert.deepEqual(seen.map(f=>original.files.indexOf(f)),[0,1,1,2])
  assert.equal(queued.files.length,0)
})

test('canceling before or during an upload stops the queue and preserves an unconfirmed caption',async ()=>{
  for(const alreadyAborted of [true,false]){
    const original=draft()
    const ctl=new AbortController()
    let calls=0
    if(alreadyAborted)ctl.abort()
    await assert.rejects(sendAttachments('sender',original,ctl.signal,async ()=>{
      calls++
      ctl.abort()
    },()=>assert.fail('late reply consumed the draft')),{name:'AbortError'})
    assert.equal(calls,alreadyAborted?0:1)
    assert.equal(original.text,'Notes')
    assert.equal(original.files.length,3)
  }
})
