import {it,expect,vi,afterEach} from 'vitest';
import {copyText} from './clipboard';
const execDescriptor=Object.getOwnPropertyDescriptor(document,'execCommand');
afterEach(()=>{document.body.innerHTML='';vi.unstubAllGlobals();if(execDescriptor)Object.defineProperty(document,'execCommand',execDescriptor);else Reflect.deleteProperty(document,'execCommand')});
it('fallback preserves invoking focus',async()=>{
 const button=document.createElement('button');document.body.appendChild(button);button.focus();
 vi.stubGlobal('navigator',{clipboard:{writeText:vi.fn().mockResolvedValue(undefined)}});
 expect(await copyText('sample')).toBe(true);expect(document.activeElement).toBe(button);
 vi.stubGlobal('navigator',{clipboard:undefined});
 Object.defineProperty(document,'execCommand',{value:vi.fn(()=>true),configurable:true});
 expect(await copyText('sample')).toBe(true);
 const got=document.activeElement===button;
 expect(got).toBe(true);
});
