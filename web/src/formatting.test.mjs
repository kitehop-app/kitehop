import assert from 'node:assert/strict'
import test from 'node:test'
import {equationMacros,messageTokens} from './formatting.ts'

function all(text) {
  const result=[]
  function visit(tokens) {
    for(const token of tokens){
      result.push(token)
      if(token.tokens)visit(token.tokens)
      if(token.items)visit(token.items)
      if(token.type==='table')for(const row of [token.header,...token.rows])for(const cell of row)visit(cell.tokens)
    }
  }
  visit(messageTokens(text))
  return result
}
const equations=text=>all(text).filter(t=>t.type==='equation').map(t=>[t.tex,t.display])

test('inline and display equations stay intact inside Markdown',()=>{
  assert.deepEqual(equations('One $x_1$ and \\(a^2+b^2\\) end.'),[['x_1',false],['a^2+b^2',false]])
  assert.deepEqual(equations('$$\n\\frac{x}{2}\n$$\n\n\\[x^2 + y^2\\]'),[['\n\\frac{x}{2}\n',true],['x^2 + y^2',true]])
  assert.deepEqual(equations('> **结果** $a_b + c_d$\n\n| 值 | 数量 |\n| --- | ---: |\n| $x^2$ | 2 |'),
    [['a_b + c_d',false],['x^2',false]])
  assert.deepEqual(equations('$x+\\$+y$'),[['x+\\$+y',false]])
})

test('equation aliases preserve source and leave prose, code and links alone',async()=>{
  const {renderToString}=await import('katex')
  for(const [raw,expected,display] of [
    ['$\\eq$','=',false],['$\\alpha \\eq 10$','α=10',false],['$\\equiv$','≡',false],
    ['[\\eq]','=',true],['[\\alpha]','α',true],['[\\Omega]','Ω',true],['\\[\\alpha\\]','α',true]
  ]){
    const item=all(raw).find(t=>t.type==='equation')
    assert.equal(item.raw,raw)
    assert.equal(item.display,display)
    const html=renderToString(item.tex,{displayMode:item.display,output:'mathml',macros:equationMacros()})
    assert.equal(html.split('<annotation')[0].replace(/<[^>]+>/g,''),expected)
  }
  for(const text of ['[a]','[\\alpha](url)','note [\\alpha]','\`[\\alpha]\`','[\\alpha][ref]',
    '[\\alpha]: https://example.com','[\\S]','[\\quad]','[\\relax]','[\\unknown]']){
    assert.deepEqual(equations(text),[])
  }
  assert.throws(()=>renderToString('\\eqxyz',{macros:equationMacros()}))
})

test('display math keeps blank lines and Markdown block markers inside the expression',()=>{
  const source='Before\n$$\na = 1\n- b = 2\n$$\nthen\n\\[\nx = 1\n\ny = 2\n\\]\nAfter'
  assert.deepEqual(messageTokens(source).map(t=>t.type),['paragraph','equation','paragraph','equation','paragraph'])
  assert.deepEqual(equations(source),[['\na = 1\n- b = 2\n',true],['\nx = 1\n\ny = 2\n',true]])
  for(const prefix of ['* ','> ','# ','---','+ ']){
    const tex='\nA\n'+prefix+'b\n'
    assert.deepEqual(equations('$$'+tex+'$$'),[[tex,true]])
  }
  assert.deepEqual(equations('~~~tex\n'+source+'\n~~~'),[])
  assert.deepEqual(equations('$$x$$ and $$y$$'),[['x',true],['y',true]])
})

test('the installed lexers preserve literal text and the MathML renderer is available',async()=>{
  const raw='a < b && "x" \'y\''
  const url='https://example.com/?a=1&b=2'
  const items=all('\u0060'+raw+'\u0060 \\<\\&\\"\\\' '+url+'\n\n- [x] Done\n- [ ] Next')
  assert.equal(items.find(t=>t.type==='codespan').text,raw)
  assert.equal(items.filter(t=>t.type==='escape').map(t=>t.text).join(''),'<&"\'')
  assert.equal(items.find(t=>t.type==='link').tokens[0].text,url)
  assert.deepEqual(items.filter(t=>t.type==='checkbox').map(t=>t.checked),[true,false])
  const math=await import('katex')
  assert.equal(typeof math.render,'function')
  assert.match(math.renderToString('结果 = x_1',{output:'mathml',strict:'ignore'}),/<msub>/)
})

test('prices, escaped delimiters and code are never parsed as math',()=>{
  for(const s of ['It costs $10.50 or $12.00.', '$2–$5', 'A$20/$30', '$5 + $10 = $15',
    '\\$x\\$', '$ x $', 'Unclosed $x', '`$x$` `\\(x\\)`', '```js\nconst amount = "$x$"\n```',
    '    $$z^2$$', 'mixed $open\nclose$']){
    assert.deepEqual(equations(s),[],s)
  }
  assert.deepEqual(equations('花费$5，角度是$(x+1)$'),[['(x+1)',false]])
  assert.deepEqual(equations('$温度$C'),[['温度',false]])
  assert.deepEqual(equations('It costs $5. The angle is $x^2$.'),[['x^2',false]])
  for(const s of ['It costs $5 ($x^2$)','花费$5，角度是$x^2$','花费$5，$x^2$','花费$5。$x^2$','Use $HOME/$USER and $x^2$','$FOO:$BAR $x^2$']){
    assert.deepEqual(equations(s),[['x^2',false]],s)
  }
})

test('common blocks and plain HTML remain tokens, never rendered HTML strings',()=>{
  const items=all('# Title\n\n1. First\n2. Second\n\n> *Note* with **bold**\n\n| X | Y |\n|:--|--:|\n| 0 | 1 |\n\n`inline`\n\n```sh\necho Hi\n```\n\n<script>alert(1)</script>')
  for(const kind of ['heading','list','blockquote','em','strong','table','codespan','code','html']){
    assert.ok(items.some(t=>t.type===kind),kind)
  }
  assert.equal(items.find(t=>t.type==='list').ordered,true)
  assert.deepEqual(items.find(t=>t.type==='table').align,['left','right'])
  assert.equal(items.find(t=>t.type==='html').raw,'<script>alert(1)</script>')
})

test('excessive formatting leaves the source available to the plain renderer',()=>{
  for(const text of ['x'.repeat(16385),'$x$ '.repeat(25),'**x** '.repeat(600),'| cell '.repeat(40),'a\n'.repeat(513)]){
    assert.equal(messageTokens(text),undefined)
  }
})
