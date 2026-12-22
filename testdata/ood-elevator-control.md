# Elevator control system requirements (OOD eval fixture)

The elevator car shall maintain at least 50 millimeters of clearance from the shaft walls during travel.

When a door obstruction is detected, the controller shall reverse the door movement.

If the load weight exceeds 110 percent of rated capacity, the system shall not initiate travel.

While the car is in motion, the maintenance panel shall not be accessible to passengers.

Where firefighter-priority mode is engaged, the controller shall ignore all hall calls.

When the car reaches a destination floor, the doors shall open within 2 seconds of stop.

If the emergency stop button is pressed, the controller shall halt the car at the next safe floor.

While the elevator is in maintenance lockout, hall buttons shall not accept calls.

Where automatic rescue operation is configured, the controller shall move the car to the nearest floor on power loss.

When the car velocity exceeds 110 percent of nominal, the brake shall engage.

If the door fails to close within 30 seconds, the controller shall sound an alarm.

The system shall not move the car if the door zone sensor reports the door open.

When the floor-sensing system loses signal, the controller shall stop the car at the nearest floor and isolate it from service.

Where group dispatching is configured, the controller may rebalance car assignments at any time.

While in fire service mode, the elevator shall not respond to any call other than the designated recall floor.
