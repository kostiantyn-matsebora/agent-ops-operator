import { Breadcrumb, BreadcrumbItem, PageBreadcrumb } from '@patternfly/react-core'
import { Link } from 'react-router-dom'
import { EntityIcon } from './Entity'
import { PlainText } from './Text'

// Breadcrumbs.
//
// Every detail view in this console is reached from somewhere — a graph node, a
// problem in the overview rollup, a queue row, an inventory table — and several
// of those cross pages. Browser Back handles one hop; a trail says where you
// ARE, which matters when the hop came from a link you did not choose.
//
// The last crumb is deliberately not a link: it is the page you are on.

export interface Crumb {
  label: string
  to?: string
  /** The object's own declared icon beside the label, on its own page. */
  icon?: string
  /** The object's kind, for the kind default `icon` falls back to. Omitted where the crumb names no object (a bare page title). */
  kind?: string
}

export function Crumbs({ items }: { items: Crumb[] }) {
  return (
    <PageBreadcrumb hasBodyWrapper={false}>
      <Breadcrumb>
        {items.map((c, i) => {
          const last = i === items.length - 1
          const icon = (c.icon || c.kind) && <EntityIcon kind={c.kind ?? ''} icon={c.icon} />
          return (
            <BreadcrumbItem key={`${c.label}-${i}`} isActive={last}>
              {c.to && !last ? (
                <Link to={c.to}>
                  {icon} <PlainText>{c.label}</PlainText>
                </Link>
              ) : (
                <>
                  {icon} <PlainText>{c.label}</PlainText>
                </>
              )}
            </BreadcrumbItem>
          )
        })}
      </Breadcrumb>
    </PageBreadcrumb>
  )
}
