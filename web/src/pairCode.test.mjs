import assert from 'node:assert/strict'
import test from 'node:test'
import QRCode from 'qrcode'
import jsQR from 'jsqr'
import {opticalCode,scannedDigits} from './pairCode.ts'

test('the optical challenge is local and preserves leading zeros',()=>{
  const {modules}=QRCode.create(opticalCode('000506'))
  const size=(modules.size+8)*6
  const rgba=new Uint8ClampedArray(size*size*4).fill(255)
  for(let y=0;y<size;y++)for(let x=0;x<size;x++){
    const i=Math.floor(y/6)-4,j=Math.floor(x/6)-4
    if(i>=0&&j>=0&&i<modules.size&&j<modules.size&&modules.get(i,j)){
      const offset=(y*size+x)*4
      rgba.fill(0,offset,offset+3)
    }
  }
  assert.equal(scannedDigits(jsQR(rgba,size,size).data),'000506')
})

test('do not treat arbitrary codes or links as pairing responses',()=>{
  for(const input of ['123456','kitehop:pair:1:123456\n','kitehop:pair:1:01234',
    'kitehop:pair:2:123456','kitehop:pair:1:１２３４５６','https://example.org/123456'])
    assert.equal(scannedDigits(input),undefined)
  assert.throws(()=>opticalCode('12345'))
})
