CREATE TABLE address_pools (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 organization_id uuid NOT NULL REFERENCES organizations(id),
 vlan integer NOT NULL CHECK (vlan BETWEEN 1 AND 4094),
 subnet cidr NOT NULL CHECK (family(subnet)=4),
 first_ip inet NOT NULL,
 last_ip inet NOT NULL,
 gateway inet,
 dns text NOT NULL,
 CHECK (first_ip <<= subnet AND last_ip <<= subnet AND first_ip <= last_ip),
 CHECK (gateway IS NULL OR (gateway <<= subnet AND gateway NOT BETWEEN first_ip AND last_ip)),
 UNIQUE(organization_id,vlan,id)
);

CREATE TABLE address_reservations (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 organization_id uuid NOT NULL,
 vlan integer NOT NULL,
 pool_id uuid NOT NULL,
 host_id uuid NOT NULL REFERENCES host_connections(id),
 generation text NOT NULL,
 address inet NOT NULL,
 guest text NOT NULL,
 vm_id uuid,
 FOREIGN KEY(organization_id,vlan,pool_id) REFERENCES address_pools(organization_id,vlan,id),
 UNIQUE(organization_id,vlan,address),
 UNIQUE(organization_id,host_id,vlan,guest),
 UNIQUE(organization_id,vm_id)
);
