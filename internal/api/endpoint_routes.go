package api

import (
	"context"
	"errors"
	"fmt"
	"net"
)

type endpointRoute struct {
	id     string
	domain string
}

func (s *Server) syncServiceEndpointRoutes(serviceID string) error {
	return s.syncServiceEndpointRoutesExcept(serviceID, "")
}

func (s *Server) syncServiceEndpointRoutesExcept(serviceID, excludedEndpointID string) error {
	var status, containerID string
	var port int
	if err := s.db.QueryRowContext(context.Background(),
		"SELECT status, container_id, port FROM services WHERE id = ?", serviceID,
	).Scan(&status, &containerID, &port); err != nil {
		return fmt.Errorf("load service route target: %w", err)
	}

	endpoints, err := s.loadServiceEndpointRoutes(serviceID)
	if err != nil {
		return err
	}
	if status != "running" || containerID == "" {
		return s.removeServiceEndpointRoutesFromList(serviceID, endpoints)
	}

	containerIP, err := s.container.GetContainerIP(containerID)
	if err != nil {
		return fmt.Errorf("get container IP for route sync: %w", err)
	}
	if net.ParseIP(containerIP) == nil {
		return fmt.Errorf("container route IP is invalid")
	}
	backendURL := "http://" + net.JoinHostPort(containerIP, fmt.Sprintf("%d", port))
	for _, endpoint := range endpoints {
		if endpoint.id == excludedEndpointID {
			continue
		}
		if err := s.proxy.RegisterEndpoint(endpoint.id, endpoint.domain, backendURL); err != nil {
			return fmt.Errorf("register endpoint %s: %w", endpoint.id, err)
		}
	}
	if excludedEndpointID != "" {
		if err := s.proxy.UnregisterRoute(excludedEndpointID); err != nil {
			return fmt.Errorf("unregister endpoint %s: %w", excludedEndpointID, err)
		}
	}
	if err := s.proxy.UnregisterLegacyServiceRoute(serviceID); err != nil {
		return fmt.Errorf("remove legacy service route: %w", err)
	}
	return nil
}

func (s *Server) removeServiceEndpointRoutes(serviceID string) error {
	endpoints, err := s.loadServiceEndpointRoutes(serviceID)
	if err != nil {
		return err
	}
	return s.removeServiceEndpointRoutesFromList(serviceID, endpoints)
}

func (s *Server) removeServiceEndpointRoutesFromList(serviceID string, endpoints []endpointRoute) error {
	var errs []error
	for _, endpoint := range endpoints {
		if err := s.proxy.UnregisterRoute(endpoint.id); err != nil {
			errs = append(errs, fmt.Errorf("remove endpoint %s route: %w", endpoint.id, err))
		}
	}
	if err := s.proxy.UnregisterLegacyServiceRoute(serviceID); err != nil {
		errs = append(errs, fmt.Errorf("remove legacy service route: %w", err))
	}
	return errors.Join(errs...)
}

func (s *Server) loadServiceEndpointRoutes(serviceID string) ([]endpointRoute, error) {
	rows, err := s.db.Query("SELECT id, domain FROM endpoints WHERE service_id = ? ORDER BY id", serviceID)
	if err != nil {
		return nil, fmt.Errorf("load service endpoints: %w", err)
	}
	defer rows.Close()
	endpoints := make([]endpointRoute, 0)
	for rows.Next() {
		var endpoint endpointRoute
		if err := rows.Scan(&endpoint.id, &endpoint.domain); err != nil {
			return nil, fmt.Errorf("scan service endpoint: %w", err)
		}
		endpoints = append(endpoints, endpoint)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate service endpoints: %w", err)
	}
	return endpoints, nil
}

func (s *Server) syncAllServiceEndpointRoutes() error {
	rows, err := s.db.Query("SELECT id FROM services ORDER BY id")
	if err != nil {
		return fmt.Errorf("load services for route sync: %w", err)
	}
	var serviceIDs []string
	for rows.Next() {
		var serviceID string
		if err := rows.Scan(&serviceID); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan service for route sync: %w", err)
		}
		serviceIDs = append(serviceIDs, serviceID)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close service route query: %w", err)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate services for route sync: %w", err)
	}

	var errs []error
	for _, serviceID := range serviceIDs {
		if err := s.syncServiceEndpointRoutes(serviceID); err != nil {
			errs = append(errs, fmt.Errorf("sync service %s routes: %w", serviceID, err))
		}
	}
	return errors.Join(errs...)
}
