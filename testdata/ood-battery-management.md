# Battery management system controller

When the charger is connected, the controller shall illuminate the charge indicator.

When cell temperature is critical, the controller shall open the main contactor.

When cell temperature is critical, the controller shall not open the main contactor.

When the state of charge is low, the controller shall throttle the discharge current.

When the state of charge is low, the controller shall not throttle the discharge current.

The controller shall not enable fast charge together with enabling cell balancing.

When the pack is authorized, the controller shall enable fast charge.

When the pack is authorized, the controller shall enable cell balancing.

When the cells are unbalanced, the controller shall start a balancing cycle.

A cell shall be considered unbalanced when the voltage delta exceeds 50 millivolts.

The controller shall log every contactor state change.
