## ADDED Requirements

### Requirement: The in-flight run indicator discloses its lifecycle sequence

The working indicator SHALL offer a disclosure that reveals every lifecycle
event the current run has produced so far, in arrival order, not only the
latest one.

The indicator's resting state SHALL stay a single, fixed-size card: elapsed
time, the latest event, and a count.

Opening the disclosure SHALL NOT change the resting state's size, and
SHALL NOT trigger a network request. The fuller list SHALL come from
events the browser already holds.

#### Scenario: The count becomes inspectable

- **WHEN** a working run has produced three lifecycle events and the
  indicator shows "3 events"
- **THEN** opening the disclosure lists all three, each labelled, in the
  order they arrived

#### Scenario: Collapsed by default

- **WHEN** a run is in flight and its indicator first renders
- **THEN** the card shows only elapsed time, the latest event and the
  count, at its normal fixed size

### Requirement: A stuck pod's reason is labelled in plain words

The working indicator SHALL render a `runtime.waiting` event with a label
naming its reason in plain words, so a person sees why a pod has not
started instead of an unchanging "runtime starting".

#### Scenario: An image pull reads as itself

- **WHEN** the working run's latest event is a `runtime.waiting` event
  reporting an unavailable image
- **THEN** the indicator's latest-event line names the image-unavailable
  reason, not a generic "runtime starting"
