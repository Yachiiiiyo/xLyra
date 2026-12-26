import { useState } from 'react'
import * as PopoverPrimitive from '@radix-ui/react-popover'
import { Ellipsis, PencilLine, Trash2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { Button } from '@/components/ui/button'

const ITEM_CLASS = 'flex w-full items-center gap-3 px-3 py-2 text-left text-body font-medium transition-colors hover:bg-fill-3 disabled:cursor-not-allowed disabled:opacity-40'

export function RouteGroupActionsMenu({ deleteDisabled, onEdit, onDelete }: { deleteDisabled?: boolean; onEdit: () => void; onDelete: () => void }) {
  const { t } = useTranslation('routes')
  const [open, setOpen] = useState(false)
  function run(action: () => void) {
    setOpen(false)
    action()
  }
  return (
    <PopoverPrimitive.Root open={open} onOpenChange={setOpen}>
      <PopoverPrimitive.Trigger asChild>
        <Button size="icon-sm" variant="ghost" className="size-7 text-label-2 hover:text-label" aria-label={t('groups.actions.menu')}><Ellipsis /></Button>
      </PopoverPrimitive.Trigger>
      <PopoverPrimitive.Portal>
        <PopoverPrimitive.Content align="end" sideOffset={6} className="z-[120] w-44 overflow-hidden lg-regular rounded-inner py-1">
          <button type="button" className={`${ITEM_CLASS} text-label`} onClick={() => run(onEdit)}><PencilLine className="size-4" />{t('groups.actions.edit')}</button>
          <button type="button" className={`${ITEM_CLASS} text-danger`} disabled={deleteDisabled} onClick={() => run(onDelete)}><Trash2 className="size-4" />{t('groups.actions.delete')}</button>
        </PopoverPrimitive.Content>
      </PopoverPrimitive.Portal>
    </PopoverPrimitive.Root>
  )
}
