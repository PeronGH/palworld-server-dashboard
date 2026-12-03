'use client'

import { useEffect, useRef, useState } from 'react'
import { useServer } from '@/lib/server-context'
import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { FieldLabel } from '@/components/ui/field'
import { toast } from 'sonner'

const MIN_LEN = 6

export function PanelSettingsDialog({
  open,
  onOpenChange,
}: {
  open: boolean
  onOpenChange: (open: boolean) => void
}) {
  const { config, setConfig } = useServer()

  const [currentPw, setCurrentPw] = useState('')
  const [newPw, setNewPw] = useState('')
  const [confirmPw, setConfirmPw] = useState('')
  const [busy, setBusy] = useState(false)
  const contentRef = useRef<HTMLDivElement>(null)

  // Click outside the dialog closes it (AlertDialog blocks outside-close by default).
  useEffect(() => {
    if (!open) return
    const onDown = (e: MouseEvent) => {
      if (contentRef.current && !contentRef.current.contains(e.target as Node)) {
        onOpenChange(false)
      }
    }
    const id = window.setTimeout(() => document.addEventListener('mousedown', onDown), 0)
    return () => {
      window.clearTimeout(id)
      document.removeEventListener('mousedown', onDown)
    }
  }, [open, onOpenChange])

  useEffect(() => {
    if (!open) {
      setCurrentPw('')
      setNewPw('')
      setConfirmPw('')
    }
  }, [open])

  const changeAdminPassword = async () => {
    if (newPw.length < MIN_LEN) {
      toast.error(`New password must be at least ${MIN_LEN} characters`)
      return
    }
    if (newPw !== confirmPw) {
      toast.error('New passwords do not match')
      return
    }
    setBusy(true)
    try {
      const res = await fetch('/api/panel-auth/admin-password', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ currentPassword: currentPw, newPassword: newPw }),
      })
      const data = await res.json().catch(() => ({}))
      if (!res.ok) {
        toast.error(data.error || 'Failed to change password')
        return
      }
      // Keep the current session alive under the new credential.
      if (config) setConfig({ ...config, adminPassword: newPw })
      toast.success('Admin password changed')
      setCurrentPw('')
      setNewPw('')
      setConfirmPw('')
    } catch {
      toast.error('Failed to change password')
    } finally {
      setBusy(false)
    }
  }

  return (
    <AlertDialog open={open} onOpenChange={onOpenChange}>
      <AlertDialogContent ref={contentRef} className="max-w-md">
        <AlertDialogHeader>
          <AlertDialogTitle className="font-mono uppercase tracking-[0.2em]">Panel Settings</AlertDialogTitle>
          <AlertDialogDescription>
            Manage the panel&apos;s own login credentials. These are separate from the game server.
          </AlertDialogDescription>
        </AlertDialogHeader>

        <div className="space-y-5">
          {/* Admin password */}
          <section className="space-y-2">
            <p className="text-xs font-semibold uppercase tracking-[0.16em] text-foreground/80">Admin Password</p>
            <div className="space-y-1">
              <FieldLabel htmlFor="panel-cur-pw">Current password</FieldLabel>
              <Input id="panel-cur-pw" type="password" autoComplete="current-password" value={currentPw} onChange={(e) => setCurrentPw(e.target.value)} />
            </div>
            <div className="space-y-1">
              <FieldLabel htmlFor="panel-new-pw">New password</FieldLabel>
              <Input id="panel-new-pw" type="password" autoComplete="new-password" value={newPw} onChange={(e) => setNewPw(e.target.value)} />
            </div>
            <div className="space-y-1">
              <FieldLabel htmlFor="panel-conf-pw">Confirm new password</FieldLabel>
              <Input id="panel-conf-pw" type="password" autoComplete="new-password" value={confirmPw} onChange={(e) => setConfirmPw(e.target.value)} />
            </div>
            <Button size="sm" onClick={changeAdminPassword} disabled={busy || !currentPw || !newPw} className="w-full">
              Change admin password
            </Button>
          </section>

        </div>

        <AlertDialogFooter>
          <AlertDialogCancel disabled={busy}>Close</AlertDialogCancel>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}
