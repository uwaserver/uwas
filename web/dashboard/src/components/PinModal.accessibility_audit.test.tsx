import {it,expect,vi} from 'vitest';
import {render,screen} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import {createElement as h,useState} from 'react';
import PinModal from './PinModal';
it('close icon has accessible name',()=>{
 render(h(PinModal,{open:true,onCancel:vi.fn(),onConfirm:vi.fn()}));
 expect(screen.getByRole('button',{name:'Cancel'})).toBeTruthy();
 const got=screen.queryByRole('button',{name:'Close dialog'})!==null;

 expect(got).toBe(true);
});
function Harness(){const [open,setOpen]=useState(false);return h('div',null,
 h('button',{onClick:()=>setOpen(true)},'Open PIN'),
 h(PinModal,{open,onCancel:()=>setOpen(false),onConfirm:()=>setOpen(false)}))}
it('dismiss returns focus to opener',async()=>{
 render(h(Harness));const user=userEvent.setup(),opener=screen.getByRole('button',{name:'Open PIN'});
 await user.click(opener);expect(screen.getByPlaceholderText('Enter pin code')).toHaveFocus();
 await user.click(screen.getByRole('button',{name:'Cancel'}));
 const got=document.activeElement===opener;

 expect(got).toBe(true);
});
