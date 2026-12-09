package ui

import (
	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

const ActionBtn = `
inline-flex
h-8
items-center
gap-1.5
rounded
border
border-transparent
bg-fill/60
px-2.5
text-xs
font-medium
text-fg
cursor-pointer
transition-colors
hover:bg-fill
hover:text-fg
`

const PrimaryActionBtn = `
inline-flex
h-8
items-center
gap-1.5
rounded
border
border-accent
bg-accent
px-2.5
text-xs
font-medium
text-accent-fg
cursor-pointer
transition-opacity
hover:opacity-90
`

const DangerActionBtn = `
inline-flex
h-8
items-center
gap-1.5
rounded
border
border-transparent
bg-danger-soft
px-2.5
text-xs
font-medium
text-danger-soft-fg
cursor-pointer
transition-colors
hover:bg-danger-soft-hover
active:bg-danger-soft-active
`

const SelectedActionBtn = `
inline-flex
h-8
items-center
gap-1.5
rounded
border
border-transparent
bg-fg
px-2.5
text-xs
font-medium
text-bg
cursor-pointer
transition-opacity
hover:opacity-90
`

const CompactActionBtn = ActionBtn + `
!h-auto
!px-2
!py-1
!text-xs
`

const CompactPrimaryActionBtn = PrimaryActionBtn + `
!h-auto
!px-2
!py-1
!text-xs
`

const CompactSelectedActionBtn = SelectedActionBtn + `
!h-auto
!px-2
!py-1
!text-xs
`

const ModalButtonSizing = `
!h-auto
!px-3
!py-1
!text-sm
`

const ModalActionBtn = ActionBtn + `
` + ModalButtonSizing + `
`

const ModalPrimaryActionBtn = PrimaryActionBtn + `
` + ModalButtonSizing + `
`

const ModalDangerActionBtn = DangerActionBtn + `
` + ModalButtonSizing + `
`

const IconBtnClass = `
inline-flex
size-8
items-center
justify-center
rounded
border
border-transparent
bg-fill/60
text-muted
cursor-pointer
transition-colors
hover:bg-fill
hover:text-fg
`

const DangerIconBtnClass = `
inline-flex
size-8
items-center
justify-center
rounded
border
border-danger/40
bg-danger/10
text-danger
cursor-pointer
transition-colors
hover:bg-danger
hover:text-danger-fg
`

func VerticalBar(extra_cls string) Node {
	return Div(Class("mx-1 my-1 w-px bg-fill " + extra_cls))
}
