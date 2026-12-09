package ui

import (
	"fmt"
	"github.com/factorialhq/factor/ds"

	. "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// a picker's test ids: the picker, its button, and each option
type PickerTestIDs struct {
	Picker       string
	PickerButton string
	PickerOption string
}

type FixedListPickerOption[T comparable] struct {
	Value   T
	Label   string
	Display Node
	// when set the option shows disabled with this reason instead of being selectable
	DisabledReason string
}

type FixedListPickerClientSideProps[T comparable] struct {
	ID                    string
	TestIDs               PickerTestIDs
	Label                 string
	Selected              ds.Signal[T]
	Options               []FixedListPickerOption[T]
	InitialContent        Node
	InitialContentVariant PickerInitialContentVariant
	InitialContainerClass string
	InitialContainerAttrs Group
	Autofocus             bool
}

type FixedListPickerPatchedBackProps[T comparable] struct {
	ID                    string
	TestIDs               PickerTestIDs
	Label                 string
	Selected              T
	Options               []FixedListPickerOption[T]
	InitialContent        Node
	InitialContentVariant PickerInitialContentVariant
	InitialContainerClass string
	InitialContainerAttrs Group
	Autofocus             bool
	// the trigger shows the selection but does not open
	Disabled bool
	OnSelect func(T) string
}

type FixedListPickerLazyProps struct {
	ID                    string
	TestIDs               PickerTestIDs
	Label                 string
	InitialContent        Node
	InitialContentVariant PickerInitialContentVariant
	InitialContainerClass string
	InitialContainerAttrs Group
	Autofocus             bool
	RequestRoute          string
}

func FixedListPickerLazyContentID(id string) string {
	return id + "LazyDropdownContent"
}

type fixedListPickerLayoutProps struct {
	ID                    string
	TestIDs               PickerTestIDs
	Label                 string
	DropdownContent       Node
	InitialContent        Node
	InitialContentVariant PickerInitialContentVariant
	InitialContainerClass string
	InitialContainerAttrs Group
	Autofocus             bool
	Disabled              bool
}

func fixedListPickerOption[T comparable](option FixedListPickerOption[T], testIDs PickerTestIDs) PickerOption {
	return PickerOption{
		Value:   fmt.Sprint(option.Value),
		Label:   option.Label,
		Display: option.Display,
		Attrs: Group{
			If(testIDs.PickerOption != "", Data("testid", testIDs.PickerOption)),
			Data("picker-option-value", fmt.Sprint(option.Value)),
		},
	}
}

func FixedListPickerContent[T comparable](props FixedListPickerPatchedBackProps[T]) Node {
	var selected []PickerOption
	var candidates []PickerOption
	for _, option := range props.Options {
		pickerOption := fixedListPickerOption(option, props.TestIDs)
		if option.Value == props.Selected {
			pickerOption.IsSelected = Checked()
			pickerOption.DisableCursorPointer = true
			selected = append(selected, pickerOption)
			continue
		}
		if option.DisabledReason != "" {
			pickerOption.DisableCursorPointer = true
			pickerOption.Attrs = append(pickerOption.Attrs, Aria("disabled", "true"), Class("cursor-not-allowed opacity-50"))
			pickerOption.Display = DisabledReasonTooltip(Span(pickerOption.Display), "", Text(option.DisabledReason))
			candidates = append(candidates, pickerOption)
			continue
		}
		pickerOption.OnClick = Fstr(`
				{{onSelect}}
			`, map[string]string{
			"onSelect": props.OnSelect(option.Value),
		})
		candidates = append(candidates, pickerOption)
	}
	return PickerDropdownContent(PickerDropdownContentProps{
		Selected:   selected,
		Candidates: candidates,
	})
}

func FixedListPickerClientSide[T comparable](props FixedListPickerClientSideProps[T]) Node {
	candidates := make([]PickerOption, 0, len(props.Options))
	for _, option := range props.Options {
		value := ds.Lit(option.Value).JS()
		pickerOption := fixedListPickerOption(option, props.TestIDs)
		pickerOption.IsSelected = Data("attr", Fstr(
			"{'checked': {{selected}} === {{value}}}",
			map[string]string{
				"selected": props.Selected.JS(),
				"value":    value,
			},
		))
		pickerOption.OnClick = Fstr(`
				{{selected}} = {{value}}
			`, map[string]string{
			"selected": props.Selected.JS(),
			"value":    value,
		})
		candidates = append(candidates, pickerOption)
	}

	return fixedListPickerLayout(fixedListPickerLayoutProps{
		ID:                    props.ID,
		TestIDs:               props.TestIDs,
		Label:                 props.Label,
		DropdownContent:       PickerDropdownContent(PickerDropdownContentProps{Candidates: candidates}),
		InitialContent:        props.InitialContent,
		InitialContentVariant: props.InitialContentVariant,
		InitialContainerClass: props.InitialContainerClass,
		InitialContainerAttrs: props.InitialContainerAttrs,
		Autofocus:             props.Autofocus,
	})
}

func FixedListPickerPatchedBack[T comparable](props FixedListPickerPatchedBackProps[T]) Node {
	if props.OnSelect == nil {
		panic("FixedListPickerPatchedBackProps must have an OnSelect")
	}
	return fixedListPickerLayout(fixedListPickerLayoutProps{
		ID:                    props.ID,
		TestIDs:               props.TestIDs,
		Label:                 props.Label,
		DropdownContent:       FixedListPickerContent(props),
		InitialContent:        props.InitialContent,
		InitialContentVariant: props.InitialContentVariant,
		InitialContainerClass: props.InitialContainerClass,
		InitialContainerAttrs: props.InitialContainerAttrs,
		Autofocus:             props.Autofocus,
		Disabled:              props.Disabled,
	})
}

func FixedListPickerLazy(props FixedListPickerLazyProps) Node {
	if props.RequestRoute == "" {
		panic("FixedListPickerLazyProps must have a RequestRoute")
	}
	return PickerLayout(PickerLayoutProps{
		ID:     props.ID,
		TestID: props.TestIDs.Picker,
		LabelInnerContent: func() Node {
			if props.Label == "" {
				return nil
			}
			return Text(props.Label)
		}(),
		InitialContent: PickerInitialContentProps{
			Node:                  props.InitialContent,
			Variant:               props.InitialContentVariant,
			Autofocus:             props.Autofocus,
			TestID:                props.TestIDs.PickerButton,
			InitialContainerClass: props.InitialContainerClass,
			InitialContainerAttrs: props.InitialContainerAttrs,
		},
		DropdownContent: DropdownContentProps{
			Node: Div(
				ID(FixedListPickerLazyContentID(props.ID)),
				Class("px-3 py-2 font-sans text-xs uppercase text-muted"),
				Text("Loading..."),
			),
			IgnoreMorph: true, // fixed-list endpoint patches the nested content root directly
		},
		OpenURL: props.RequestRoute,
	})
}

func fixedListPickerLayout(props fixedListPickerLayoutProps) Node {
	var labelContent Node
	if props.Label != "" {
		labelContent = Text(props.Label)
	}
	return PickerLayout(PickerLayoutProps{
		ID:                props.ID,
		TestID:            props.TestIDs.Picker,
		Disabled:          props.Disabled,
		LabelInnerContent: labelContent,
		InitialContent: PickerInitialContentProps{
			Node:                  props.InitialContent,
			Variant:               props.InitialContentVariant,
			Autofocus:             props.Autofocus,
			TestID:                props.TestIDs.PickerButton,
			InitialContainerClass: props.InitialContainerClass,
			InitialContainerAttrs: props.InitialContainerAttrs,
		},
		DropdownContent: DropdownContentProps{
			Node: props.DropdownContent,
		},
	})
}
