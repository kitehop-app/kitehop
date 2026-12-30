import test from 'node:test'
import assert from 'node:assert/strict'
import {canEndChat,archiveChat,mergeDirectory,canInvite,canPair,client,endChat,listChats,searchScope,supportsChats} from './api.ts'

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

test('chat directory validates excerpts and invitation identities',async t=>{
  const id='1'.repeat(32),device='2'.repeat(64),peer='3'.repeat(64)
  const chat={id,device,name:'',primary:true,pending:false,grouped:true,icon:'home',author_name:'Desk',
    last_message:{author:peer,text:'Notes',time_ms:999},members:[peer],pending_devices:[]}
  const signal=new AbortController().signal
  let input=chat
  t.mock.method(globalThis,'fetch',async()=>Response.json({chats:[input]}))
  assert.deepEqual(await listChats(signal),[chat])
  for(const key of [{members:['bad']},{pending_devices:'bad'},{author_name:5},{icon:3},
    {dissolved:1},{dissolved:true},{can_dissolve:'false'},
    {last_message:{author:'bad',time_ms:1}},{last_message:{author:peer,time_ms:1,file:{}}}]){
    input={...chat,...key}
    await assert.rejects(listChats(signal),/^Error: service$/)
  }
})

test('only joined custom chats can be left and only authorized active chats can be dissolved',async t=>{
  const chat={id:'1'.repeat(32),device:'2'.repeat(64),name:'Study',primary:false,grouped:true,pending:false}
  const signal=new AbortController().signal
  const sent=[]
  t.mock.method(globalThis,'fetch',async (url,{method,body})=>{
    sent.push([url,method,JSON.parse(body)])
    return Response.json(url.endsWith('/leave')?{cleanup:true}:{})
  })
  for(const flags of [{primary:true},{incoming:true},{grouped:false},{pending:true}]){
    const blocked={...chat,...flags,can_dissolve:true}
    assert.ok(!canInvite(blocked))
    for(const action of ['leave','dissolve']){
      assert.ok(!canEndChat(blocked,action))
      await assert.rejects(endChat(blocked,action,signal),/^Error: forbidden$/)
    }
  }
  const member={...chat,can_dissolve:true}
  const local={...member,dissolved:true}
  assert.ok(canInvite(chat))
  assert.ok(!canInvite(local))
  for(const blocked of [chat,{...chat,can_dissolve:false},local]){
    assert.ok(canEndChat(blocked,'leave'))
    await assert.rejects(endChat(blocked,'dissolve',signal),/^Error: forbidden$/)
  }
  assert.equal(await endChat(member,'dissolve',signal),false)
  assert.equal(await endChat(local,'leave',signal),true)
  assert.deepEqual(sent,['dissolve','leave'].map(verb=>['/api/chats/'+chat.id+'/'+verb,'POST',{device:chat.device}]))
})

test('busy operations and malformed responses cannot confirm deletion',async t=>{
  const chat={id:'1'.repeat(32),device:'2'.repeat(64),name:'Study',primary:false,grouped:true,pending:false}
  const signal=new AbortController().signal
  let response
  t.mock.method(globalThis,'fetch',async()=>response)
  for(const value of [[],null,0,{cleanup:'true'},{error:'forbidden'}]){
    response=Response.json(value)
    await assert.rejects(endChat(chat,'leave',signal),/^Error: service$/)
  }
  response=Response.json({error:'busy'},{status:409})
  await assert.rejects(endChat(chat,'leave',signal),/^Error: busy$/)
})

test('invitations, aliases and pairing choices address only their intended chat',async t=>{
  const sent=[]
  t.mock.method(globalThis,'fetch',async (url,{method,body})=>{
    sent.push([url,method,JSON.parse(body)])
    return Response.json({})
  })
  const first='1'.repeat(32),second='2'.repeat(32)
  const a='a'.repeat(64),b='b'.repeat(64)
  const signal=new AbortController().signal
  await client(first).action('alias',signal,{device:a,name:''})
  await client(second).action('invite',signal,{devices:[a,b]})
  await client(first).action('pair-device',signal,{history:'new'})
  assert.deepEqual(sent,[
    ['/api/chats/'+first+'/alias','POST',{device:a,name:''}],
    ['/api/chats/'+second+'/invite','POST',{devices:[a,b]}],
    ['/api/chats/'+first+'/pair-device','POST',{history:'new'}],
  ])
})

test('only a current device without unfinished pairing can start adding another',()=>{
  const status={pending:false,rejoin_pending:false,removed:false}
  assert.equal(canPair(),false)
  for(const grouped of [false,true]){
    assert.ok(canPair({...status,grouped}))
    for(const flag of Object.keys(status)){
      assert.equal(canPair({...status,grouped,[flag]:true}),false)
    }
  }
})

test('search ownership changes with chat membership or identity, not previews',()=>{
  const a={id:'a',device:'1',grouped:true}, b={id:'b',device:'2',grouped:true}
  const scope=searchScope([a,b])
  assert.equal(searchScope([{...b,author_name:'Phone'},{...a,name:'Desk',last_message:{text:'hello'}}]),scope)
  assert.equal(searchScope([a,b,{id:'new',device:'3',grouped:false}]),scope)
  assert.notEqual(searchScope([a,{...b,device:'3'}]),scope)
  assert.notEqual(searchScope([a,{...b,grouped:false}]),scope)
  assert.notEqual(searchScope([a,{...b,id:'c'}]),scope)
})

test('archiving and restoring a dissolved chat use local visibility, never departure',async t=>{
  const chat={id:'1'.repeat(32),device:'2'.repeat(64),name:'Study',primary:false,grouped:true,pending:false,dissolved:true}
  const signal=new AbortController().signal
  const calls=[]
  t.mock.method(globalThis,'fetch',async (url,{method,body})=>{
    calls.push([url,method,JSON.parse(body)])
    return Response.json({})
  })
  for(const flags of [{primary:true},{incoming:true},{pending:true},{grouped:false},{dissolved:false},{device:''},{hidden:'true'}]){
    await assert.rejects(archiveChat({...chat,...flags},signal),/^Error: forbidden$/)
  }
  await archiveChat(chat,signal)
  await archiveChat({...chat,hidden:true},signal)
  assert.deepEqual(calls,[true,false].map(hidden=>['/api/chats/'+chat.id+'/visibility','POST',{device:chat.device,hidden}]))
  assert.ok(canEndChat({...chat,hidden:true},'leave'))
})

test('hidden history cannot be a live chat or imply a successful write on malformed responses',async t=>{
  const chat={id:'1'.repeat(32),device:'2'.repeat(64),name:'Study',primary:false,grouped:true,pending:false,dissolved:true,hidden:true}
  const base={...chat,id:'3'.repeat(32),primary:true,dissolved:false,hidden:false}
  const signal=new AbortController().signal
  let reply={chats:[base,chat]}
  t.mock.method(globalThis,'fetch',async()=>Response.json(reply))
  assert.deepEqual(await listChats(signal),[base,chat])
  for(const override of [{hidden:1},{dissolved:false},{primary:true},{incoming:true},{grouped:false},{pending:true}]){
    reply={chats:[base,{...chat,...override}]}
    await assert.rejects(listChats(signal),/^Error: service$/)
  }
  for(reply of [null,[],false,{error:'expired'}]){
    await assert.rejects(archiveChat(chat,signal),/^Error: service$/)
  }
})

test('an unrelated preview refresh preserves the archived row but a round trip invalidates it',()=>{
  const group={id:'1'.repeat(32),device:'2'.repeat(64),name:'Study',primary:false,grouped:true,pending:false,dissolved:true}
  const main={...group,id:'3'.repeat(32),primary:true,dissolved:false}
  const initial=[main,group]
  assert.equal(mergeDirectory(initial,structuredClone(initial)),initial)
  const changed=mergeDirectory(initial,[{...main,last_message:{text:'New',author:main.device,time_ms:1}},{...group}])
  assert.equal(changed[1],group)
  assert.equal(changed[0].last_message.text,'New')
  const archived=mergeDirectory(changed,[{...main},{...group,hidden:true}])
  const restored=mergeDirectory(archived,structuredClone(initial))
  assert.notEqual(restored[1],group)
  assert.deepEqual(restored,initial)
  assert.deepEqual(mergeDirectory(restored,[main]),[main])
})
