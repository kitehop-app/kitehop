import test from 'node:test'
import assert from 'node:assert/strict'
import {client,listChats,supportsChats} from './api.ts'

test('chat clients have immutable paths across delayed reads and writes',async t=>{
  const paths=[]
  t.mock.method(globalThis,'fetch',async (url,opts)=>{
    paths.push([url,opts.method])
    return new Response('{"id":"ok"}')
  })
  const a='a'.repeat(32),b='b'.repeat(32)
  const one=client(a), two=client(b)
  const signal=new AbortController().signal
  const later=Promise.resolve().then(()=>one.action('answer',signal,{prompt:'test',answer:'yes'}))
  await two.action('messages',signal,{text:'hello'})
  await later
  await one.readPreview('old','m','bytes',signal)
  await two.fileAction('new','f','clear',signal)
  assert.deepEqual(paths,[
    ['/api/chats/'+b+'/messages','POST'],['/api/chats/'+a+'/answer','POST'],
    ['/api/chats/'+a+'/files/m/preview','POST'],['/api/chats/'+b+'/files/f/clear','POST']])
  for (const id of ['a','../',a+'/status',b+' ',a.toUpperCase()]) assert.throws(()=>client(id))
})

test('unavailable catalog and malformed responses fail closed',async t=>{
  const signal=new AbortController().signal
  let body=''
  let status=503
  t.mock.method(globalThis,'fetch',async()=>new Response(body,{status}))
  for(const text of ['','null','<html>offline','{"error":7}']){
    body=text
    await assert.rejects(supportsChats(signal),/^Error: service$/)
    await assert.rejects(client('').get('status',signal),/^Error: service$/)
  }
  status=200
  for(const text of ['null','{"chats":"invalid"}','{"chats":[]}']){
    body=text
    await assert.rejects(listChats(signal),/^Error: service$/)
  }
})
