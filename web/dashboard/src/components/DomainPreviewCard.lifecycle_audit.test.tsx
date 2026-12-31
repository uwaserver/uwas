import {it,expect,vi,afterEach} from 'vitest';
import {render,screen,fireEvent,act,cleanup} from '@testing-library/react';
import {createElement as h} from 'react';
import DomainPreviewCard from './DomainPreviewCard';
const api=vi.hoisted(()=>({fetchPreviewLinks:vi.fn(),createPreviewLink:vi.fn(),revokePreviewLink:vi.fn()}));vi.mock('@/lib/api',()=>api);
const link=(token:string)=>({token,domain:'a.test',url:'http://'+token+'.example.test/',created:'2030-01-01T00:00:00Z',expires:'2030-01-02T00:00:00Z'});
function deferred<T>(){let resolve!:(v:T)=>void;const promise=new Promise<T>(r=>{resolve=r});return {promise,resolve}}
const execDescriptor=Object.getOwnPropertyDescriptor(document,'execCommand');
afterEach(()=>{cleanup();vi.useRealTimers();vi.unstubAllGlobals();vi.resetAllMocks();if(execDescriptor)Object.defineProperty(document,'execCommand',execDescriptor);else Reflect.deleteProperty(document,'execCommand')});
const shown=(token:string)=>screen.queryByRole('link',{name:'http://'+token+'.example.test/'})!==null;
it('newest list survives initial response',async()=>{
 const old=deferred<ReturnType<typeof link>[]>();api.fetchPreviewLinks.mockReturnValueOnce(old.promise).mockResolvedValueOnce([link('new')]);api.createPreviewLink.mockResolvedValue(link('new'));
 render(h(DomainPreviewCard,{host:'a.test'}));
 fireEvent.click(screen.getByRole('button',{name:'Create preview link'}));await act(async()=>{});
 expect(shown('new')).toBe(true);
 await act(async()=>{old.resolve([link('old')]);await old.promise});
 const got=shown('new');
 expect(got).toBe(true);
});
it('copy uses available legacy clipboard fallback',async()=>{
 const native=vi.fn().mockResolvedValue(undefined);vi.stubGlobal('navigator',{clipboard:{writeText:native}});
 api.fetchPreviewLinks.mockResolvedValue([link('a')]);render(h(DomainPreviewCard,{host:'a.test'}));await act(async()=>{});
 fireEvent.click(screen.getByTitle('Copy link'));await act(async()=>{});
 expect(native).toHaveBeenCalledWith(link('a').url);
 vi.stubGlobal('navigator',{clipboard:undefined});const legacy=vi.fn(()=>true);Object.defineProperty(document,'execCommand',{value:legacy,configurable:true});
 fireEvent.click(screen.getByTitle('Copy link'));await act(async()=>{});
 const got=legacy.mock.calls.length;
 expect(got).toBe(1);
});
it('copy feedback timer belongs to most recent copy',async()=>{
 vi.useFakeTimers();vi.stubGlobal('navigator',{clipboard:{writeText:vi.fn().mockResolvedValue(undefined)}});
 api.fetchPreviewLinks.mockResolvedValue([link('a'),link('b')]);render(h(DomainPreviewCard,{host:'a.test'}));await act(async()=>{});
 const buttons=screen.getAllByTitle('Copy link');
 fireEvent.click(buttons[0]);await act(async()=>{});
 expect(buttons[0].querySelector('.lucide-check')).not.toBeNull();
 await act(async()=>{vi.advanceTimersByTime(1000)});fireEvent.click(buttons[1]);await act(async()=>{});
 expect(buttons[1].querySelector('.lucide-check')).not.toBeNull();
 await act(async()=>{vi.advanceTimersByTime(500)});
 const got=buttons[1].querySelector('.lucide-check')!==null;
 expect(got).toBe(true);
});
